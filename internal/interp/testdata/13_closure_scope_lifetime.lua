-- Closures must keep captured loop locals alive even though the interpreter
-- recycles uncaptured scopes between iterations and calls. Each factory call
-- returns a closure over that call's own scope; the loop then reuses the
-- recycled slots for the next iteration, and the earlier closures must not
-- observe the newer values.
local makers = {}
for i = 1, 4 do
  local label = "v" .. i
  local factor = i * 10
  makers[i] = function(n)
    return label .. "=" .. n * factor
  end
end
print(makers[1](1))
print(makers[2](2))
print(makers[3](3))
print(makers[4](4))
for k = 1, 4 do
  print(makers[k](k))
end

-- A closure captured before a goto rewinds the block must still see its slots.
local seen = {}
do
  local i = 0
  ::top::
  i = i + 1
  seen[i] = function() return i end
  if i < 3 then goto top end
end
print(seen[1](), seen[2](), seen[3]())

-- Repeat with a closure over the body local: the condition still sees the
-- body's scope, and each iteration's binding must survive in its closure.
local rs = {}
local i = 0
repeat
  local x = i
  i = i + 1
  rs[#rs + 1] = function() return x end
until i >= 3
print(rs[1](), rs[2](), rs[3]())

-- Generic for with a closure over the loop variables.
local gs = {}
for idx, v in ipairs({"a", "b"}) do
  local tag = v
  gs[#gs + 1] = function() return tag .. idx end
end
print(gs[1](), gs[2]())

-- Nested loops: the inner body has a closure, so each iteration needs its own
-- binding (fresh scope), while the outer body reuses one scope per loop.
local fns = {}
local out = {}
for a = 1, 2 do
  local av = a * 100
  for b = 1, 2 do
    local bv = b
    local key = a .. ":" .. b
    fns[#fns + 1] = function() return av + bv end
    table.insert(out, key)
  end
end
print(table.concat(out, " "))
print(fns[1](), fns[2](), fns[3](), fns[4]())
