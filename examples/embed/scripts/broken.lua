-- Deliberately broken: the host skips this plugin at compile time.
function on_tick(dt: number): number
	local total = 0 -- inferred number
	total = "oops" -- cannot assign a string to a number
	return total + dt
end
