package runtime

// The interpreter's call chain, kept per Env so debug.traceback can report
// the interpreted functions that are running. The interpreter pushes a frame
// around every interpreted function body and pops it with a defer, so a
// panic unwinds the frames on its way out — after a pcall recovers, the
// stack is exactly as it was before the call.
//
// Coroutines split the chain: the resumer's parked frames stay on the Env's
// own stack while the body runs, and Lua reports only the running chain. The
// coroutine library therefore repoints framesPtr at the body's stack for the
// duration of a resume. A framesMu guards the whole structure, because one
// Env may also run pure scripts from several goroutines at once; with Lua
// calls serialized, the chain is exact, and under concurrency the report is
// best effort.

// traceFrame is one interpreted function or chunk on the call chain.
type traceFrame struct {
	name  string // function name ("" for anonymous)
	src   string // chunk name the code was defined in ("@init.lua", "=(string)")
	line  int    // call-site line in the caller, 0 when unknown
	chunk bool   // a running chunk rather than a function
}

// frameStack returns the chain the running code pushes onto: the Env's own
// stack, or the running coroutine's while one is resumed. Callers hold
// framesMu.
func (e *Env) frameStack() *[]traceFrame {
	if e.framesPtr != nil {
		return e.framesPtr
	}
	return &e.frames
}

// FrameToken binds a pushed frame to the exact frame stack selected at push
// time. It is a value token so interpreter calls do not allocate a cleanup
// closure on every frame.
type FrameToken struct {
	owner *Env
	stack *[]traceFrame
}

func (e *Env) pushFrameToken(f traceFrame) FrameToken {
	e.framesMu.Lock()
	st := e.frameStack()
	*st = append(*st, f)
	e.callLine = 0
	e.framesMu.Unlock()
	return FrameToken{owner: e, stack: st}
}

func (e *Env) pushNamedFrameToken(srcName, fnName string) FrameToken {
	e.framesMu.Lock()
	st := e.frameStack()
	f := traceFrame{name: fnName, src: srcName, line: e.callLine}
	*st = append(*st, f)
	e.callLine = 0
	e.framesMu.Unlock()
	return FrameToken{owner: e, stack: st}
}

// PopFrameToken removes the frame bound to token. The token must be used once.
// A zero token is ignored. The token owner supplies the lock, so a token cannot
// accidentally mutate another environment's traceback stack.
func (e *Env) PopFrameToken(token FrameToken) {
	if token.owner == nil || token.stack == nil {
		return
	}
	token.owner.popFrameFrom(token.stack)
}

func (e *Env) pushFrame(f traceFrame) func() {
	token := e.pushFrameToken(f)
	return func() { e.PopFrameToken(token) }
}

func (e *Env) pushNamedFrame(srcName, fnName string) func() {
	token := e.pushNamedFrameToken(srcName, fnName)
	return func() { e.PopFrameToken(token) }
}

func (e *Env) popFrameFrom(st *[]traceFrame) {
	e.framesMu.Lock()
	defer e.framesMu.Unlock()
	if n := len(*st); n > 0 {
		(*st)[n-1] = traceFrame{}
		*st = (*st)[:n-1]
	}
}

func (e *Env) popFrame() {
	e.framesMu.Lock()
	defer e.framesMu.Unlock()
	st := e.frameStack()
	if n := len(*st); n > 0 {
		(*st)[n-1] = traceFrame{}
		*st = (*st)[:n-1]
	}
}

// framesSnapshot copies the running call chain, excluding the newest skip frames.
func (e *Env) framesSnapshot(skip int64) []traceFrame {
	e.framesMu.Lock()
	defer e.framesMu.Unlock()
	st := *e.frameStack()
	if skip >= int64(len(st)) {
		return nil
	}
	return append([]traceFrame(nil), st[:len(st)-int(skip)]...)
}

// PushFrame records an interpreted function call: srcName is the chunk the
// function was defined in, fnName its name ("" for anonymous), and the
// call-site line left by SetCallLine is attached. Interpreter plumbing;
// hosts normally never call this.
func (e *Env) PushFrame(srcName, fnName string) {
	e.pushNamedFrame(srcName, fnName)
}

// PushFrameBound is PushFrame with a cleanup bound to the stack selected by
// this push. It is used by the interpreter across coroutine suspension.
func (e *Env) PushFrameBound(srcName, fnName string) func() {
	return e.pushNamedFrame(srcName, fnName)
}

// PushFrameToken records a function frame and returns an allocation-free
// cleanup token for the interpreter.
func (e *Env) PushFrameToken(srcName, fnName string) FrameToken {
	return e.pushNamedFrameToken(srcName, fnName)
}

// PushChunk records a running chunk (a program's main chunk or a chunk
// produced by load), named like Lua chunknames ("@file.lua", "=(string)").
func (e *Env) PushChunk(srcName string) {
	e.pushFrame(traceFrame{name: srcName, src: srcName, chunk: true})
}

// PushChunkBound is PushChunk with a cleanup bound to the stack selected by
// this push.
func (e *Env) PushChunkBound(srcName string) func() {
	return e.pushFrame(traceFrame{name: srcName, src: srcName, chunk: true})
}

// PushChunkToken records a chunk frame and returns an allocation-free cleanup
// token for the interpreter.
func (e *Env) PushChunkToken(srcName string) FrameToken {
	return e.pushFrameToken(traceFrame{name: srcName, src: srcName, chunk: true})
}

// PopFrame removes the frame pushed last. The interpreter defers this around
// every body, so panics unwind frames before pcall recovers.
func (e *Env) PopFrame() { e.popFrame() }

// SetCallLine records the line of the call being made; the next PushFrame
// attaches it to the callee's frame and clears it. Interpreter plumbing.
func (e *Env) SetCallLine(line int) {
	e.framesMu.Lock()
	e.callLine = line
	e.framesMu.Unlock()
}

// swapFramesPtr repoints the running chain (used by the coroutine library
// around a resume) and clears the pending call line, returning the previous
// pointer.
func (e *Env) swapFramesPtr(p *[]traceFrame) *[]traceFrame {
	e.framesMu.Lock()
	defer e.framesMu.Unlock()
	prev := e.framesPtr
	e.framesPtr = p
	e.callLine = 0
	return prev
}
