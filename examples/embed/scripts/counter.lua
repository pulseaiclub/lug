local counted: number = 0
function on_tick(dt: number): ()
	counted = counted + dt
end
function on_unload(): ()
	print("counter: total " .. counted)
end
