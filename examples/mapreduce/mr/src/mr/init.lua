-- mr: map/reduce for lug.
--
-- Classic shape, three phases:
--
--   map      run over every input, emitting key/value pairs
--            (map(item) returns { key = value, ... }).
--   shuffle  the library groups emitted values by key.
--   reduce   fold each key's values into one result (default: sum).
--
-- The map phase runs on cooperative worker coroutines. Every worker
-- processes exactly one input per resume and then yields, so a job
-- interleaves its workers and stays responsive: on_progress fires between
-- inputs, and a worker error propagates to the driver with the remaining
-- workers closed.
--
-- Everything is single-threaded by construction: a lug Env runs one
-- coroutine at a time, so the shared counters below need no locking.

-- Keys and values are chosen by the caller. The demo narrows them to
-- strings and numbers, while other jobs can supply a different reducer.
type Entries = { [any]: any }
type Reducer = (any, {any}) -> any
type Progress = (number, number) -> ()
local M = {}

-- mr.job(spec) -> results
--
-- spec.inputs       list of inputs (required)
-- spec.map          function(item) -> { key = value, ... } (required)
-- spec.reduce       function(key, values) -> reduced (default: sum)
-- spec.workers      cooperative map workers (default: 4)
-- spec.on_progress  function(done, total), called between inputs
--
-- Returns a table mapping key -> reduced value.
function M.job(spec: { [string]: any }): Entries
	if spec.inputs == nil then
		error("mr.job: spec.inputs is required")
	end
	if spec.map == nil then
		error("mr.job: spec.map is required")
	end
	local inputs: {any} = spec.inputs
	local map: (any) -> Entries = spec.map
	-- The driver calls reduce(key, values); the default ignores the key and
	-- sums the bucket, so mr.sum stays usable as a plain list helper.
	local reduce: Reducer = spec.reduce or function(_: any, values: {number}): number
		return M.sum(values)
	end
	local worker_count: number = spec.workers or 4
	if worker_count < 1 then
		worker_count = 1
	end
	local on_progress: Progress? = spec.on_progress

	local grouped = {} -- key -> list of emitted values
	local cursor = 1
	local done = 0
	local total = #inputs

	local workers: {thread} = {}
	for _ = 1, worker_count do
		workers[#workers + 1] = coroutine.create(function(): ()
			while true do
				local idx = cursor
				if idx > total then
					return
				end
				cursor = idx + 1
				local emissions: Entries = map(inputs[idx])
				for k, v in pairs(emissions) do
					local bucket = grouped[k]
					if bucket == nil then
						bucket = {}
						grouped[k] = bucket
					end
					bucket[#bucket + 1] = v
				end
				done = done + 1
				if on_progress ~= nil then
					on_progress(done, total)
				end
				coroutine.yield()
			end
		end)
	end

	-- Driver: round-robin over the workers until every one has run out of
	-- inputs. A failing worker is surfaced; the survivors are closed.
	local running = {}
	for i = 1, worker_count do
		running[i] = workers[i]
	end
	while true do
		local busy = false
		for i = 1, worker_count do
			if running[i] ~= nil then
				local co: thread = running[i]
				local ok, err = coroutine.resume(co)
				if not ok then
					M.shutdown(running)
					error(err, 0)
				end
				if coroutine.status(co) == "dead" then
					running[i] = nil
				else
					busy = true
				end
			end
		end
		if not busy then
			break
		end
	end

	-- Reduce: fold every key's values into one result.
	local results: Entries = {}
	for key, values: {any} in pairs(grouped) do
		results[key] = reduce(key, values)
	end
	return results
end

-- mr.shutdown(workers) -> () : close every live worker and empty the list.
-- The driver calls this when a worker fails, so suspensions never leak
-- their goroutines. pairs, not #workers: workers that already finished are
-- cleared holes, and a hole ends a # sequence.
function M.shutdown(workers: {any}): ()
	for i, co in pairs(workers) do
		if type(co) == "thread" and coroutine.status(co) == "suspended" then
			coroutine.close(co)
		end
		workers[i] = nil
	end
end

-- mr.sum(values) -> number: sum a list. mr.job uses it as the default
-- reduce, which ignores the key.
function M.sum(values: {number}): number
	local total = 0
	for _, v: number in ipairs(values) do
		total = total + v
	end
	return total
end

return M
