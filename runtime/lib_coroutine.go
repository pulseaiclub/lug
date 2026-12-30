package runtime

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// Coroutines with Lua semantics, one goroutine per coroutine.
//
// Channel protocol. Each Coroutine owns two unbuffered channels:
//
//	resumeCh  resumer -> body   first resume: the body's arguments;
//	                        later resumes: the results of the pending yield;
//	                        a kill marker (coKill) when the coroutine is closed
//	yieldCh   body -> resumer  what happened: yielded (yield's arguments),
//	                        returned (the body's results) or failed (*LuaError)
//
// resume marks the coroutine running, hands it the arguments on resumeCh and
// blocks on yieldCh. The body goroutine runs the function; coroutine.yield
// (running on the body goroutine) sends a "yielded" event on yieldCh and then
// blocks on resumeCh for the next resume. Because both channels are
// unbuffered, exactly one of the two goroutines is running Lua code at any
// moment; that is what keeps a single Env safe without any further locking.
//
// Current coroutine. yield, isyieldable and running must know which
// coroutine the caller is executing in, but Fn only carries the *Env. The
// running coroutine is therefore recorded per Env (see setCurrentCoroutine).
// resume records it before handing control to the body and restores the
// previous entry after the body hands control back, so a body always observes
// itself as current and, once it yields, its resumer observes the caller it
// had. resume must be called with the same Env the coroutine was created in
// (interpreted code always is).
//
// Goroutine lifetime. A suspended coroutine keeps its body goroutine blocked
// on resumeCh. coroutine.close breaks that block with a kill marker; the
// body goroutine sees the marker where a resume would arrive and exits
// (runtime.Goexit runs its deferred frames), so an explicitly closed
// coroutine leaks nothing. A suspended coroutine that nobody resumes or
// closes still parks its goroutine — Go cannot collect a channel-blocked
// goroutine — so close is the way to reclaim one. A coroutine that is never
// resumed starts no goroutine (the body is launched lazily by the first
// resume).

// Coroutine is a Lua coroutine (type "thread"): a function that can suspend
// itself with coroutine.yield and be resumed with coroutine.resume. The body
// runs on its own goroutine, started by the first resume.
type Coroutine struct {
	mu      sync.Mutex // guards state and started
	state   coState
	started bool // body goroutine has been launched

	frames []traceFrame // the body's call chain while suspended (see frames.go)
	depth  atomic.Int64 // active interpreted calls in this coroutine chain

	fn  Fn   // the body as given to create
	env *Env // the Env captured by create; the body runs against it

	resumeCh chan coResume // resumer -> body: arguments, or a kill marker
	yieldCh  chan coEvent  // body -> resumer: yielded, returned or failed
	done     chan struct{} // closed after body defers and frame cleanup complete
}

// coState is the internal status of a Coroutine; the names are the strings
// coroutine.status reports.
type coState uint8

const (
	coSuspended coState = iota
	coRunning
	coNormal // it resumed another coroutine, which is now running
	coDead
)

func (s coState) String() string {
	switch s {
	case coSuspended:
		return "suspended"
	case coRunning:
		return "running"
	case coNormal:
		return "normal"
	}
	return "dead"
}

// coEvent is the body's report to the resumer.
type coEvent struct {
	kind coEventKind
	vals []Value   // coYielded: yield's arguments; coReturned: the body's results
	err  *LuaError // coFailed: the error the body raised
}

// coResume is the message a resume (or a close) hands to the body on
// resumeCh. args holds the body's first arguments or a pending yield's
// results; kill breaks a suspended body out of its wait.
type coResume struct {
	args []Value
	kill bool
}

// coKill is the marker close sends to break a suspended body out of its
// wait. It is recognized as a message, not by its payload, so it cannot be
// confused with a zero-argument resume (which sends nil args).
var coKill = coResume{kill: true}

type coEventKind uint8

const (
	coYielded coEventKind = iota
	coReturned
	coFailed
)

// Thread returns the coroutine, or nil if v is not a thread.
func (v Value) Thread() *Coroutine {
	if v.kind == KindThread {
		return v.ptr.(*Coroutine)
	}
	return nil
}

func (co *Coroutine) value() Value { return Value{kind: KindThread, ptr: co} }

// Status returns "suspended", "running", "normal" or "dead": the value
// coroutine.status reports for co.
func (co *Coroutine) Status() string {
	co.mu.Lock()
	defer co.mu.Unlock()
	return co.state.String()
}

func (co *Coroutine) setState(s coState) {
	co.mu.Lock()
	co.state = s
	co.mu.Unlock()
}

// currentCoroutine returns the coroutine whose body is running in env (nil
// on the main coroutine). The resume/yield handshake serializes Lua
// execution per Env, so the plain field needs no lock of its own.
func currentCoroutine(env *Env) *Coroutine {
	return env.curCo
}

// setCurrentCoroutine makes co the current coroutine of env (nil clears it)
// and returns the coroutine that was current before.
func setCurrentCoroutine(env *Env, co *Coroutine) *Coroutine {
	prev := env.curCo
	env.curCo = co
	return prev
}

// installCoroutine registers the global "coroutine" table.
func installCoroutine(e *Env) {
	lib := NewTable()
	set := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, name)) }
	set("create", coroutineCreate)
	set("resume", coroutineResume)
	set("yield", coroutineYield)
	set("status", coroutineStatus)
	set("wrap", coroutineWrap)
	set("isyieldable", coroutineIsYieldable)
	set("running", coroutineRunning)
	set("close", coroutineClose)
	e.Set("coroutine", TableVal(lib))
}

// newCoroutine builds a suspended coroutine for f. from names the library
// function called, for the argument error message.
func newCoroutine(env *Env, f Value, from string) *Coroutine {
	body := f.closure()
	if body == nil {
		// Tables and userdata call through __call (see Call); nothing else is
		// a function.
		m := MetaOf(f)
		if m == nil || m.Get(String("__call")).kind != KindFunction {
			Errorf("bad argument #1 to '%s' (function expected, got %s)", from, f.Type())
		}
	}
	co := &Coroutine{
		env:      env,
		resumeCh: make(chan coResume),
		yieldCh:  make(chan coEvent),
		done:     make(chan struct{}),
	}
	if body != nil {
		co.fn = body.Fn
	} else {
		co.fn = func(env *Env, args []Value) []Value { return Call(env, f, args) }
	}
	return co
}

func coroutineCreate(env *Env, args []Value) []Value {
	return []Value{newCoroutine(env, Arg(args, 0), "create").value()}
}

func coroutineResume(env *Env, args []Value) []Value {
	co := Arg(args, 0).Thread()
	if co == nil {
		Errorf("bad argument #1 to 'resume' (coroutine expected)")
	}
	return co.resume(env, Tail(args, 1))
}

// resume runs co's body until it yields or returns. It returns
// {true, results...} when the body yields or finishes, and {false, err} when
// the body raised an error or co cannot be resumed (dead, or not suspended).
func (co *Coroutine) resume(env *Env, args []Value) []Value {
	if env != co.env {
		return []Value{False, String("cannot resume coroutine from a different environment")}
	}
	// Status check and transition happen under the mutex; the channel
	// handshake happens outside it so that resuming a coroutine that is not
	// suspended is refused instead of deadlocking.
	co.mu.Lock()
	if co.state != coSuspended {
		msg := "cannot resume non-suspended coroutine"
		if co.state == coDead {
			msg = "cannot resume dead coroutine"
		}
		co.mu.Unlock()
		return []Value{False, String(msg)}
	}
	co.state = coRunning
	first := !co.started
	co.started = true
	co.mu.Unlock()

	// The coroutine we are running in (nil on the main coroutine) is "normal"
	// while it waits for us and "running" again once we hand control back.
	prev := setCurrentCoroutine(env, co)
	if prev != nil {
		prev.setState(coNormal)
	}
	// The body's frames go on its own chain, so a traceback inside the
	// coroutine reports its frames rather than the resumer's parked ones.
	prevFrames := env.swapFramesPtr(&co.frames)
	if first {
		go co.body()
	}
	co.resumeCh <- coResume{args: args} // the body's first arguments, or a pending yield's results
	ev := <-co.yieldCh                  // yielded, returned or failed
	env.swapFramesPtr(prevFrames)

	setCurrentCoroutine(env, prev)
	if prev != nil {
		prev.setState(coRunning)
	}
	if ev.kind == coYielded {
		co.setState(coSuspended)
	} else {
		// The body reports before its deferred cleanup runs. Wait for that
		// cleanup before restoring the resumer's frame chain.
		<-co.done
		co.setState(coDead)
	}

	if ev.kind == coFailed {
		return []Value{False, ev.err.Value}
	}
	out := make([]Value, len(ev.vals)+1)
	out[0] = True
	copy(out[1:], ev.vals)
	return out
}

// body is the coroutine's goroutine. It runs the function once and reports
// the outcome on yieldCh; Lua errors and Go panics are captured here and
// never propagate on this goroutine.
func (co *Coroutine) body() {
	reported := false
	defer func() {
		// runtime.Goexit does not reach Protect's return path. Report it here
		// so a resumer is never left waiting forever. A close-triggered
		// Goexit follows an already reported yield and only needs cleanup.
		if !reported && !co.isKilled() {
			co.yieldCh <- coEvent{kind: coFailed, err: &LuaError{Value: String("coroutine body exited")}}
		}
		close(co.done)
	}()

	msg := <-co.resumeCh
	if msg.kill {
		return // defensive: close normally only kills a yielded body
	}
	var results []Value
	err := Protect(func() { results = co.fn(co.env, msg.args) })
	if err != nil {
		reported = true
		co.yieldCh <- coEvent{kind: coFailed, err: err}
		return
	}
	reported = true
	co.yieldCh <- coEvent{kind: coReturned, vals: results}
}

func (co *Coroutine) isKilled() bool {
	co.mu.Lock()
	defer co.mu.Unlock()
	return co.state == coDead
}

// coroutineYield suspends the running coroutine, handing vals to its
// resumer, and returns the argument list of the next resume.
func coroutineYield(env *Env, args []Value) []Value {
	co := currentCoroutine(env)
	if co == nil {
		ErrorString("attempt to yield from outside a coroutine")
	}
	co.yieldCh <- coEvent{kind: coYielded, vals: args}
	msg := <-co.resumeCh
	if msg.kill {
		runtime.Goexit() // closed while suspended: unwind this goroutine
	}
	return msg.args
}

// close shuts a coroutine down, Lua 5.4 semantics: a suspended coroutine is
// killed (its body goroutine exits, so nothing leaks), a dead one is already
// gone, and closing the running (or resumed-but-waiting) coroutine is an
// error. It reports whether the close succeeded, with the error value on
// failure — the shape coroutine.close returns.
func (co *Coroutine) close() (Value, Value) {
	co.mu.Lock()
	switch co.state {
	case coDead:
		co.mu.Unlock()
		return True, Nil
	case coRunning, coNormal:
		co.mu.Unlock()
		ErrorString("cannot close a running coroutine")
	}
	co.state = coDead
	started := co.started
	co.mu.Unlock()
	if started {
		// Break the suspended body out of its wait and wait until its deferred
		// frame pops and other cleanup has completed. Do not let a later main
		// execution observe the target's frames half-unwound.
		co.resumeCh <- coKill
		<-co.done
	}
	return True, Nil
}

func coroutineClose(env *Env, args []Value) []Value {
	co := Arg(args, 0).Thread()
	if co == nil {
		Errorf("bad argument #1 to 'close' (coroutine expected)")
	}
	ok, errv := co.close()
	return []Value{ok, errv}
}

func coroutineStatus(env *Env, args []Value) []Value {
	co := Arg(args, 0).Thread()
	if co == nil {
		Errorf("bad argument #1 to 'status' (coroutine expected)")
	}
	return []Value{String(co.Status())}
}

// coroutineWrap returns a function that resumes the coroutine and returns its
// results. Errors, including "cannot resume dead coroutine", are raised
// rather than returned.
func coroutineWrap(env *Env, args []Value) []Value {
	co := newCoroutine(env, Arg(args, 0), "wrap")
	return []Value{NewClosure(func(env *Env, args []Value) []Value {
		r := co.resume(env, args)
		if !r[0].Truth() {
			Error(r[1])
		}
		return r[1:]
	}, "wrap")}
}

func coroutineIsYieldable(env *Env, args []Value) []Value {
	return []Value{Bool(currentCoroutine(env) != nil)}
}

// coroutineRunning returns the running thread (nil for the main coroutine)
// and whether it is the main coroutine.
func coroutineRunning(env *Env, args []Value) []Value {
	if co := currentCoroutine(env); co != nil {
		return []Value{co.value(), False}
	}
	return []Value{Nil, True}
}
