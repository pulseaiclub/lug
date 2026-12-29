package runtime

import (
	"fmt"
	"os"
	"sync/atomic"
)

// LoaderFunc compiles Lua source into a callable at run time. The lug package
// installs a typed VM-backed loader, so importing lug is enough to make load,
// loadfile and dofile available; a program that uses only the runtime package
// does not pay for the compiler and does not get them.
type LoaderFunc func(source, chunkname string) (Fn, error)

var defaultLoader atomic.Value // LoaderFunc, including a typed nil to uninstall

// InstallLoader sets the process-wide compiler for New and NewWithLibraries.
// Each environment snapshots the default at construction. Use NewWithLoader
// or NewWithOptions for an isolated choice unaffected by concurrent installs.
func InstallLoader(f LoaderFunc) { defaultLoader.Store(f) }

func installedLoader() LoaderFunc {
	f, _ := defaultLoader.Load().(LoaderFunc)
	return f
}

// HasLoader reports whether a run-time compiler is installed.
func HasLoader() bool { return installedLoader() != nil }

// installLoad registers the run-time loaders when a compiler is available.
func installLoad(e *Env) {
	if e.loader == nil {
		return
	}
	reg(e, "load", baseLoad)
	reg(e, "loadfile", baseLoadFile)
	reg(e, "dofile", baseDoFile)
	installPackage(e)
}

// baseLoad implements load(chunk [, chunkname]) for string chunks.
func baseLoad(env *Env, args []Value) []Value {
	src, ok := strOf(Arg(args, 0))
	if !ok {
		Errorf("bad argument #1 to 'load' (string expected, got %s)", Arg(args, 0).Type())
	}
	name := "=(load)"
	if n, ok := strOf(Arg(args, 1)); ok {
		name = n
	}
	fn, err := env.loader(src, name)
	if err != nil {
		return []Value{Nil, String(err.Error())}
	}
	if fn == nil {
		return []Value{Nil, String("loader returned nil function")}
	}
	return []Value{closureWithLoadEnv(env, fn, name)}
}

// closureWithLoadEnv preserves the environment used to load a chunk when a
// host calls the returned function without an explicit environment. Calls
// from Lua always pass their current environment and therefore override it.
func closureWithLoadEnv(loadEnv *Env, fn Fn, name string) Value {
	return NewClosure(func(callEnv *Env, args []Value) []Value {
		if callEnv == nil {
			callEnv = loadEnv
		}
		return fn(callEnv, args)
	}, name)
}

// baseLoadFile implements loadfile([filename]).
func baseLoadFile(env *Env, args []Value) []Value {
	fn, err := loadFile(env, args)
	if err != nil {
		return []Value{Nil, String(err.Error())}
	}
	return []Value{fn}
}

// baseDoFile implements dofile([filename]): it runs the chunk and returns its
// results, raising on errors like a normal call.
func baseDoFile(env *Env, args []Value) []Value {
	fn, err := loadFile(env, args)
	if err != nil {
		Error(String(err.Error()))
	}
	return Call(env, fn, nil)
}

func loadFile(env *Env, args []Value) (Value, error) {
	path, ok := strOf(Arg(args, 0))
	if !ok {
		return Nil, fmt.Errorf("bad argument #1 to 'loadfile' (string expected, got %s)", Arg(args, 0).Type())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Nil, err
	}
	fn, err := env.loader(string(data), "@"+path)
	if err != nil {
		return Nil, err
	}
	if fn == nil {
		return Nil, fmt.Errorf("loader returned nil function")
	}
	return closureWithLoadEnv(env, fn, "@"+path), nil
}
