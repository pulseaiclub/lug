-- The pieces lug adds to Lua's own standard library: utf8, string.pack,
-- debug.traceback, time, and the os file helpers.

-- 1. utf8: byte length vs character length, codepoints, building text, and
-- splitting characters with charpattern.
local s = "héllo wörld"
print("utf8:", #s, utf8.len(s))                    -- 13 bytes, 11 characters
print("codepoint:", utf8.codepoint(s, 2))          -- é starts at byte 2: U+00E9
print("char:", utf8.char(72, 233, 108, 108, 111))  -- numbers become text
local chars: {string} = {}
for ch: string in s:gmatch(utf8.charpattern) do
	chars[#chars + 1] = ch
end
print("chars:", table.concat(chars, "-"))
print("offset:", utf8.offset(s, 3))                -- byte where the 3rd character starts

-- 2. string.pack: binary formats for wire protocols and file layouts. The
-- hex library renders the bytes so they print.
local rec = string.pack(">I2s1", 42, "lug")        -- big-endian short, length-prefixed string
print("packed:", hex.encode(rec), "size:", rec:len())
print("packsize:", string.packsize(">I2i3"))       -- fixed-size formats know their size up front
local n: number, name: string, pos: number = string.unpack(">I2s1", rec)
print("unpacked:", n, name, pos)                   -- pos is where the next field would start

-- 3. debug.traceback: called inside a chain it names every frame; it is also
-- the usual xpcall handler.
local function inner(): string
	return debug.traceback("boom")
end
local function outer(): string
	return inner()
end
print("traceback:", outer():match("in function 'inner'"))
local ok: boolean, text: string = xpcall(function(): () error("boom") end, debug.traceback)
print("caught:", ok, text:match("^boom"))          -- the handler prefixes the message

-- 4. time: millisecond timestamps and a cancellable sleep, for retry
-- budgets and rate limits.
local started = time.now_ms()
time.sleep(0.05)
print("slept:", time.now_ms() - started >= 50)

-- 5. os file helpers: a temporary name, a rename, a delete.
local tmp = os.tmpname()
local f = assert(io.open(tmp, "w"))
f:write("data")
f:close()
assert(os.rename(tmp, tmp .. ".renamed"))
print("removed:", os.remove(tmp .. ".renamed"))
local removed: boolean?, reason: string? = os.remove(tmp .. ".renamed")
print("gone:", removed, reason ~= nil) -- removing again fails
