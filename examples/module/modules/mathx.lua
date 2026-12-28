-- Module names map to paths: modules.mathx -> modules/mathx.lua.
local M = {}

function M.add(a: number, b: number): number
	return a + b
end

function M.mul(a: number, b: number): number
	return a * b
end

return M
