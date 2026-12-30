-- The io library's file handles, plus the os file helpers. Every path lives
-- under work, a directory the Go host created for this run.

local root: string = work
local function path(name: string): string
	return root .. "/" .. name
end

-- 1. io.open returns a handle, or nil plus a reason when the file cannot be
-- opened -- a missing file is a result, not an error.
print("missing:", io.open(path("nope.txt")))
local f = assert(io.open(path("people.txt"), "w"))
f:write("ada 36\ngrace 45\n", "linus 28\n")  -- writes chain: the handle comes back
print("flush:", f:flush())
f:close()

-- 2. Read formats run in order and share one position. "l" takes a line,
-- "n" scans a number (and consumes nothing when there is none), "a" takes
-- the rest. At end of file every format reports nil except "a", which
-- returns "".
f = assert(io.open(path("people.txt"), "r"))
print("line:", f:read("l"))
print("num:", f:read("n"))        -- nil: "grace" is not a number
print("line:", f:read("l"))       -- the failed "n" consumed nothing
print("rest:", f:read("a"))
print("eof:", f:read("l"))
print("seek end:", f:seek("end", -8)) -- eight bytes before the end

-- 3. Seek positions are reported indexed from 1 (the returned 5 points at
-- the "3" of "36"), while the offset argument is a raw byte offset, like
-- C's fseek. A handle opened "r+" can patch bytes in place, and write
-- returns the handle, so calls chain.
f = assert(io.open(path("people.txt"), "r+"))
print("seek set:", f:seek("set", 4))
print("write:", f:write("41") == f)
f:close()

-- 4. io.lines opens, iterates and closes in one statement; file:lines is
-- the same iterator on a handle you open and close yourself.
for line: string in io.lines(path("people.txt")) do
	print("lines:", line)
end
f = assert(io.open(path("people.txt"), "r"))
local count = 0 -- inferred number
for _: string in f:lines() do
	count = count + 1
end
print("file:lines:", count)
f:close()

-- 5. io.output redirects io.write; restore the old default and close the
-- file yourself.
local stdout = io.output()
local log = assert(io.open(path("log.txt"), "w"))
io.output(log)
io.write("written through the default output\n")
io.output(stdout)
log:close()
log = assert(io.open(path("log.txt"), "r"))
print("log:", log:read("l"))
log:close()

-- 6. io.tmpfile hands back a scratch file that no one else can see.
local scratch = io.tmpfile()
scratch:write("note to self")
scratch:seek("set", 0)
print("tmpfile:", scratch:read("a"))
scratch:close()

-- 7. The os helpers rename and delete.
assert(os.rename(path("log.txt"), path("log2.txt")))
print("renamed:", io.open(path("log2.txt")) ~= nil)
assert(os.remove(path("people.txt")))
assert(os.remove(path("log2.txt")))
local removed: boolean?, reason: string? = os.remove(path("people.txt"))
print("gone:", removed, reason ~= nil)
