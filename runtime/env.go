package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// cleanupFunc releases one resource owned by an environment.
type cleanupFunc func() error

// Library installs one library into an environment.
type Library func(*Env)

// EnvOptions controls environment construction. Libraries are installed in the
// order given. A nil Loader disables the load/loadfile/dofile library.
type EnvOptions struct {
	Libraries []Library
	Loader    LoaderFunc
	// ExitHook replaces os.Exit for os.exit. A nil hook makes os.exit
	// terminate the whole process, like standard Lua; hosts that must
	// survive a script calling os.exit set this.
	ExitHook func(code int)
}

// Env is a Lua environment: a globals table plus the string library used for
// string indexing ("abc":upper()). Environments are independent; create one
// per Lua state. A single Env must be used from one goroutine at a time
// (coroutines created by lib_coroutine are serialized by design, so Lua code
// never runs concurrently inside one Env).
type Env struct {
	globals  *Table
	strlib   *Table
	ctx      context.Context
	loader   LoaderFunc
	pkgMu    sync.Mutex
	loading  map[string]bool // in-progress require calls, not visible in package.loaded
	exitHook func(code int)

	// lifecycleMu protects the closed flag and resources owned by this Env.
	// Close is intended to be called when no Lua code is running.
	lifecycleMu sync.Mutex
	closed      bool
	done        chan struct{}
	nextID      uint64
	cleanups    map[uint64]cleanupFunc

	// The interpreter's call chain (see frames.go): the main chain lives in
	// frames, and framesPtr points at the running chain's stack, which the
	// coroutine library repoints while a coroutine body runs. The mutex
	// guards all of it: one Env may run pure scripts from several goroutines
	// at once, and the report is exact whenever Lua calls are serialized.
	framesMu  sync.Mutex
	frames    []traceFrame
	framesPtr *[]traceFrame
	callLine  int // call-site line for the next PushFrame

	// io holds the io library's default streams (nil until the io library
	// installs; see lib_io.go).
	io *ioState

	// curCo is the coroutine whose body is currently running (nil on the
	// main coroutine). The resume/yield channel handshake serializes Lua
	// execution in this Env, so the field needs no lock of its own: each
	// side writes it before handing control over and reads it after taking
	// control back (see lib_coroutine.go).
	curCo *Coroutine

	// depth tracks the active calls on the main execution chain. Coroutine
	// chains use their own counter so a suspended coroutine cannot poison a
	// later execution on this Env.
	depth atomic.Int64
}

// EnterDepth accounts for one interpreted call and returns its depth and a
// bound release function. Binding the release to the selected chain matters
// when a coroutine is closed while its body is unwinding. The interpreter
// uses EnterDepthCounter, which avoids the per-call release closure.
func (e *Env) EnterDepth() (int64, func()) {
	counter := e.depthCounter()
	if counter == nil {
		return 0, func() {}
	}
	n := counter.Add(1)
	return n, func() { counter.Add(-1) }
}

// EnterDepthCounter is EnterDepth without the release closure: the caller
// decrements the returned counter of the running chain (the Env's own, or the
// running coroutine's) once the call is over. A nil Env returns a nil counter
// and callers must skip the decrement.
func (e *Env) EnterDepthCounter() (int64, *atomic.Int64) {
	counter := e.depthCounter()
	if counter == nil {
		return 0, nil
	}
	return counter.Add(1), counter
}

func (e *Env) depthCounter() *atomic.Int64 {
	if e == nil {
		return nil
	}
	if co := currentCoroutine(e); co != nil {
		return &co.depth
	}
	return &e.depth
}

// Context returns the environment's context. It is context.Background unless
// the host called SetContext. Blocking library calls (the http library) follow
// it, so cancelling the context aborts them.
func (e *Env) Context() context.Context {
	if e.ctx == nil {
		return context.Background()
	}
	return e.ctx
}

// SetContext sets the environment's context and returns the previous one, so a
// host can save and restore it around a call. A nil ctx means
// context.Background. The Env is single-goroutine: call this between calls,
// on the goroutine that runs Lua, not from another goroutine.
func (e *Env) SetContext(ctx context.Context) (prev context.Context) {
	prev = e.ctx
	e.ctx = ctx
	return prev
}

// Done returns a channel that is closed when the environment is closed.
// Blocking libraries use it to stop work owned by the environment.
func (e *Env) Done() <-chan struct{} { return e.done }

// Closed reports whether Close has been called.
func (e *Env) Closed() bool {
	if e == nil {
		return true
	}
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.closed
}

// operationContext combines the current host context with the environment
// lifetime. The returned context is cancelled when either one is cancelled.
func (e *Env) operationContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(e.Context())
	e.lifecycleMu.Lock()
	closed := e.closed
	done := e.done
	e.lifecycleMu.Unlock()
	if closed {
		cancel()
		return ctx, cancel
	}
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// CheckOpen raises a Lua error when the environment has been closed.
func (e *Env) CheckOpen() {
	if e == nil {
		return
	}
	e.lifecycleMu.Lock()
	closed := e.closed
	e.lifecycleMu.Unlock()
	if closed {
		ErrorString("lug: environment is closed")
	}
}

// track registers an environment-owned resource. The returned function removes
// it from the registry after the resource is closed normally.
func (e *Env) track(cleanup cleanupFunc) func() {
	if e == nil || cleanup == nil {
		return func() {}
	}
	e.lifecycleMu.Lock()
	if e.closed {
		e.lifecycleMu.Unlock()
		_ = cleanup()
		return func() {}
	}
	e.nextID++
	id := e.nextID
	if e.cleanups == nil {
		e.cleanups = make(map[uint64]cleanupFunc)
	}
	e.cleanups[id] = cleanup
	e.lifecycleMu.Unlock()
	return func() {
		e.lifecycleMu.Lock()
		delete(e.cleanups, id)
		e.lifecycleMu.Unlock()
	}
}

// Close marks the environment closed and releases the environment lifetime
// signal. It is idempotent. The host must call Close when no Lua code is
// running in this Env; blocking libraries also observe the lifetime signal.
func (e *Env) Close() error {
	if e == nil {
		return nil
	}
	e.lifecycleMu.Lock()
	if e.closed {
		e.lifecycleMu.Unlock()
		return nil
	}
	e.closed = true
	close(e.done)
	cleanups := make([]cleanupFunc, 0, len(e.cleanups))
	for _, cleanup := range e.cleanups {
		cleanups = append(cleanups, cleanup)
	}
	e.cleanups = nil
	e.lifecycleMu.Unlock()

	var errs []error
	for _, cleanup := range cleanups {
		func() {
			defer func() {
				if r := recover(); r != nil {
					errs = append(errs, fmt.Errorf("lug: environment cleanup panic: %v", r))
				}
			}()
			if err := cleanup(); err != nil {
				errs = append(errs, err)
			}
		}()
	}
	return errors.Join(errs...)
}

// ExitHook returns the hook os.exit should call instead of os.Exit, or nil
// when os.exit should terminate the process (the standard behavior).
func (e *Env) ExitHook() func(code int) { return e.exitHook }

// New creates an Env with the full standard library installed. It keeps the
// process-wide loader compatibility behavior used by older callers.
func New() *Env { return NewWithLoader(installedLoader()) }

// NewCore creates an environment without standard libraries or a loader.
func NewCore() *Env { return NewWithOptions(EnvOptions{}) }

// NewWithLibraries creates an environment with exactly the supplied libraries.
// The process-wide loader is used when LoadLibrary is among the libraries.
func NewWithLibraries(libs ...Library) *Env {
	return NewWithOptions(EnvOptions{Libraries: libs, Loader: installedLoader()})
}

// NewWithLoader creates a full environment using loader for Lua-level loading.
func NewWithLoader(loader LoaderFunc) *Env {
	return NewWithOptions(EnvOptions{
		Libraries: DefaultLibraries(),
		Loader:    loader,
	})
}

// NewWithOptions creates an environment from an explicit library list. The
// options and library list are not retained after this function returns.
func NewWithOptions(opts EnvOptions) *Env {
	e := &Env{
		globals: NewTable(), loader: opts.Loader, exitHook: opts.ExitHook,
		done: make(chan struct{}), cleanups: make(map[uint64]cleanupFunc),
	}
	e.strlib = NewTable()
	for _, f := range opts.Libraries {
		if f != nil {
			f(e)
		}
	}
	return e
}

// Get returns a global variable (nil if absent).
func (e *Env) Get(name string) Value { return e.globals.Get(String(name)) }

// Set assigns a global variable.
func (e *Env) Set(name string, v Value) { e.globals.Set(String(name), v) }

// Globals returns the globals table as a Value (_G).
func (e *Env) Globals() Value { return TableVal(e.globals) }

// StringLib returns the string library table (used for string indexing).
func (e *Env) StringLib() *Table { return e.strlib }
