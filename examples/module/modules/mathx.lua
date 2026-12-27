-- Module names map to paths: modules.mathx -> modules/mathx.lua.
local M = {}

function M.add(a, b)
	return a + b
end

function M.mul(a, b)
	return a * b
end

return M
