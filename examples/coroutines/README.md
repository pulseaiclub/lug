# coroutines

The coroutine library driven end to end, offline:

```sh
go run ./examples/coroutines
```

```
body got:  	2	3
resume 1:  	true	5
status:    	suspended
body got:  	ok
resume 2:  	true	done
status:    	dead
generator: 1 4 9 16
resume 1:  	true	from-pcall
resume 2:  	true	resumed-with:hi
resume 1:  	true	step-1
resume 2:  	true	go
status:    	dead
errored:   	false	boom
close:     	true	nil
status:    	dead
close dead:	true	nil
ok
```

What `main.lua` covers, in order:

1. **create / resume / yield** — the body suspends with `yield`, `resume`
   returns the yielded values and parks; the next resume's arguments become
   `yield`'s results. `status` reports
   `suspended` / `running` / `normal` / `dead`.
2. **Generators** — `coroutine.wrap` returns a function that resumes the
   body; driving it from a `for` loop produces one yielded value per step.
3. **yield across pcall** — suspending the body from inside a `pcall`
   suspends the whole thing, and the next resume's arguments arrive as the
   `yield`'s results.
4. **Host (Go) functions yield** — `host_step` is a Go function bound with
   `lug.Bind`; it yields once per call and returns the next resume's first
   argument. Host code participates in the protocol like interpreted code.
5. **Errors** — a body error surfaces as `resume`'s `false` return, not as a
   crash.
6. **close** — shuts a suspended coroutine down: `status` becomes `dead`,
   the body goroutine is reclaimed, and closing again stays `true`.

Coroutines are goroutine-backed: a suspended coroutine parks its goroutine
until the next resume, and `coroutine.close` reclaims it.
