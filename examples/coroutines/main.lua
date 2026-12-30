-- The coroutine library, driven end to end. The host binds one Go function
-- (host_step) that yields, so the script and the host hand control back and
-- forth through the same protocol.

-- 1. create/resume/yield: the body suspends with yield, resume returns the
-- yielded values and parks, the next resume's arguments become yield's
-- results. status reports the four states (suspended/running/normal/dead).
local co: thread = coroutine.create(function(a: number, b: number): string
	print("body got:  ", a, b)
	local back: string = coroutine.yield(a + b)
	print("body got:  ", back)
	return "done"
end)
print("resume 1:  ", coroutine.resume(co, 2, 3))  -- true  5
print("status:    ", coroutine.status(co))        -- suspended
print("resume 2:  ", coroutine.resume(co, "ok")) -- body got: ok / true done
print("status:    ", coroutine.status(co))        -- dead

-- 2. A generator: coroutine.wrap returns a function that resumes the body;
-- each call produces the next yielded value until the body returns.
local squares: {number} = {}
for v: number in coroutine.wrap(function(): ()
	for i: number = 1, 4 do
		coroutine.yield(i * i)
	end
end) do
	squares[#squares + 1] = v
end
print("generator: " .. table.concat(squares, " "))

-- 3. yield works across pcall: the yield suspends the whole body, and the
-- resume's arguments arrive as the yield's results inside the pcall.
local co3: thread = coroutine.create(function(): string
	local ok, msg = pcall(function(): string return coroutine.yield("from-pcall") end)
	return "resumed-with:" .. tostring(msg)
end)
print("resume 1:  ", coroutine.resume(co3))       -- true from-pcall
print("resume 2:  ", coroutine.resume(co3, "hi")) -- true resumed-with:hi

-- 4. Host (Go) functions yield too: host_step yields once per call, on the
-- body's goroutine, and returns the next resume's first argument.
local step: (string) -> string = host_step
local co4: thread = coroutine.create(function(): string
	return step("step-1")
end)
print("resume 1:  ", coroutine.resume(co4))        -- true step-1
print("resume 2:  ", coroutine.resume(co4, "go"))  -- true go
print("status:    ", coroutine.status(co4))        -- dead

-- 5. Errors surface as resume's false return, not as a crash.
local co5: thread = coroutine.create(function(): () error("boom") end)
print("errored:   ", coroutine.resume(co5))        -- false <error: boom>

-- 6. close shuts a suspended coroutine down: status becomes dead, the body
-- goroutine is reclaimed, and closing again stays true (idempotent).
local co6: thread = coroutine.create(function(): () coroutine.yield() end)
coroutine.resume(co6)
print("close:     ", coroutine.close(co6))         -- true
print("status:    ", coroutine.status(co6))        -- dead
print("close dead:", coroutine.close(co6))         -- true

print("ok")
