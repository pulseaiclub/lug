local M = {}

function M.shout(text: string): string
	return string.upper(text) .. "!"
end

return M
