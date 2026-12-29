package lug

import (
	"fmt"
	"os"

	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/compile"
	"github.com/pulseaiclub/lug/internal/interp"
	"github.com/pulseaiclub/lug/internal/parser"
	"github.com/pulseaiclub/lug/internal/vm"
	"github.com/pulseaiclub/lug/runtime"
)

// Run-time compilation.
//
// The default path parses, analyzes, lowers to IR and executes in the VM. The
// explicit CompileUnchecked compatibility path retains the AST interpreter for
// internal callers and tests that need an unchecked oracle.
//
// Linking this package also enables the Lua-level load, loadfile and dofile
// functions, so a script can load further scripts by itself.

func init() {
	runtime.InstallLoader(func(source, chunkname string) (Fn, error) {
		s, err := compileSource(source, chunkname)
		if err != nil {
			return nil, err
		}
		return s.Fn(), nil
	})
}

// Script is a Lua script compiled at run time. Parsing happens once, so a
// Script can be run repeatedly and concurrently.
type Script struct {
	prog        *interp.Program
	typed       runtime.Fn
	unchecked   bool
	file        *ast.File
	diagnostics []TypeError
	name        string
}

func compileSource(source, name string) (*Script, error) {
	file, err := parser.Parse([]byte(source), name)
	if err != nil {
		return nil, err
	}
	chunk, err := compile.Compile(file, name)
	if err != nil {
		if te, ok := err.(*compile.TypeErrors); ok {
			return nil, &TypedCompileError{Errors: append([]TypeError(nil), te.Errors...)}
		}
		return nil, err
	}
	return &Script{typed: vm.Chunk(chunk), file: file, name: name}, nil
}

// Compile parses, type-checks and lowers Lua source to the VM. Type errors are
// returned as a *TypedCompileError; unsupported lowering errors are returned
// directly. name labels the chunk in error messages, like Lua's chunkname
// ("=(string)", "@file.lua").
func Compile(source, name string) (*Script, error) { return compileSource(source, name) }

// CompileUnchecked parses Lua source for the explicit AST-interpreter
// compatibility path. It does not run semantic analysis and must not be used
// as the default execution route.
func CompileUnchecked(source, name string) (*Script, error) {
	file, err := parser.Parse([]byte(source), name)
	if err != nil {
		return nil, err
	}
	return &Script{prog: interp.Compile(file, name), unchecked: true, file: file, name: name}, nil
}

// CompileTyped is kept as a compatibility alias for Compile.
func CompileTyped(source, name string) (*Script, error) { return Compile(source, name) }

// CompileFile reads and compiles a Lua file.
func CompileFile(path string) (*Script, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Compile(string(data), "@"+path)
}

// Name returns the chunk name the script was compiled with.
func (s *Script) Name() string { return s.name }

// Fn returns the script as a callable value, so it can be stored in a table,
// bound as a callback, or wrapped in a coroutine.
func (s *Script) Fn() Fn {
	if s.unchecked {
		return s.prog.Chunk()
	}
	return s.typed
}

// Run executes the script in env and returns its values. Lua errors come back
// as a Go error.
func (s *Script) Run(env *Env, args ...Value) ([]Value, error) {
	if s.unchecked {
		return s.prog.Run(env, args...)
	}
	return Run(env, s.typed, args...)
}

// RunScript1 Run1 executes the script and converts its first result to T.
func RunScript1[T any](s *Script, env *Env, args ...Value) (T, error) {
	var zero T
	rets, err := s.Run(env, args...)
	if err != nil {
		return zero, err
	}
	if len(rets) == 0 {
		return zero, fmt.Errorf("lug: script %s returned no values, want %T", s.name, zero)
	}
	v, ok := As[T](rets[0])
	if !ok {
		return zero, fmt.Errorf("lug: script %s returned %s, want %T", s.name, rets[0].Type(), zero)
	}
	return v, nil
}

// DoString compiles and runs Lua source in env.
func DoString(env *Env, source string) ([]Value, error) {
	s, err := Compile(source, "=(string)")
	if err != nil {
		return nil, err
	}
	return s.Run(env)
}

// DoFile loads a Lua file and runs it in env.
func DoFile(env *Env, path string) ([]Value, error) {
	s, err := CompileFile(path)
	if err != nil {
		return nil, err
	}
	return s.Run(env)
}
