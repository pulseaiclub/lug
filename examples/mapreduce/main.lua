-- Map/reduce over a small log corpus, using the mr package straight out of
-- its source tree. Run from the repository root with a lug host that calls
-- DoFile on this file (see README.md).
--
-- Once mr/ is pushed to GitHub the same code installs instead:
--   pkg.add{ url = "github:you/mr", tag = "v1.0.0" }
--   local mr: MapReduce = require("mr")
-- with no package.path work at all.

type Document = { name: string, text: string }
type Counts = { [string]: number }
type Job = {
	inputs: {Document},
	map: (Document) -> Counts,
	reduce: ((string, {number}) -> number)?,
	workers: number?,
	on_progress: ((number, number) -> ())?,
}
type MapReduce = { job: (Job) -> Counts }

local mr_root = "examples/mapreduce/mr"
package.path = mr_root .. "/src/?.lua;" .. mr_root .. "/src/?/init.lua;" .. package.path
local mr: MapReduce = require("mr")

-- The corpus: six log pages whose word counts are easy to check by eye.
local docs: {Document} = {
	{ name = "log-001", text = "the plugin loaded the plugin config and the plugin started" },
	{ name = "log-002", text = "the worker pool spawned four workers and the workers mapped the batch" },
	{ name = "log-003", text = "an error in the reducer dropped the batch the batch was retried" },
	{ name = "log-004", text = "the plugin reduced the counts and the counts were shuffled" },
	{ name = "log-005", text = "hello from the host the host handed the corpus to the script" },
	{ name = "log-006", text = "map then shuffle then reduce then map again hello hello" },
}

-- 1. Word count: the map emits one (word, count) pair per word, the shuffle
-- groups them, and the default reduce (sum) folds each word's counts.
print("word counts over " .. #docs .. " documents:")
local ok, counts = xpcall(function(): Counts
	return mr.job({
		inputs = docs,
		map = function(doc: Document): Counts
			local out: Counts = {}
			for word: string in doc.text:gmatch("%a+") do
				local k = string.lower(word)
				-- A new word has no entry until its first count is stored.
				out[k] = (rawget(out, k) or 0) + 1
			end
			return out
		end,
		workers = 4,
		on_progress = function(done: number, total: number): ()
			if done % 2 == 0 then
				print("  mapped " .. done .. "/" .. total)
			end
		end,
	})
end, debug.traceback)
if not ok then
	error(counts, 0)
end

-- Top words by count, ties broken alphabetically.
type RankedWord = { word: string, count: number }
local ranked: {RankedWord} = {}
for word: string, count: number in pairs(counts) do
	ranked[#ranked + 1] = { word = word, count = count }
end
table.sort(ranked, function(a: RankedWord, b: RankedWord): boolean
	if a.count ~= b.count then
		return a.count > b.count
	end
	return a.word < b.word
end)
print("top words:")
for i = 1, math.min(5, #ranked) do
	print(("  %-8s %d"):format(ranked[i].word, ranked[i].count))
end

-- 2. Reduce computes anything, not just sums: average document length per
-- document name prefix.
local lengths = mr.job({ -- inferred Counts from the module interface
	inputs = docs,
	map = function(doc: Document): Counts
		return { [doc.name:match("^%a+")] = #doc.text }
	end,
	reduce = function(_: string, values: {number}): number
		local total = 0
		for _, v: number in ipairs(values) do
			total = total + v
		end
		return total / #values
	end,
	workers = 2,
})
print("average length per log:")
for prefix: string, avg: number in pairs(lengths) do
	print(("  %-6s %.1f"):format(prefix, avg))
end

print("ok")
