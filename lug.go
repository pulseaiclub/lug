// Package lug embeds Lua in Go: scripts are interpreted at run time, so there
// is no build step, no generated code, and no Go toolchain in the loop.
//
//	env := lug.New()
//	lug.Bind(env, "log", func(msg string) { fmt.Println(msg) })
//	if _, err := lug.DoFile(env, "scripts/init.lua"); err != nil {
//		log.Fatal(err)
//	}
//
// A script is compiled once into a Script and can then be run repeatedly:
//
//	s, err := lug.CompileFile("scripts/init.lua")
//	rets, err := s.Run(env, lug.String("arg"))
//
// Lua functions are ordinary values (Fn), so scripts and Go code call each
// other freely, and pcall, coroutines, metatables and the standard library work
// the same on both sides. Lua's own load, loadfile and dofile are available
// because importing this package links the interpreter.
//
// lug is a library only: there is no command and no generated code. A host
// program decides when to load and run scripts.
package lug

import (
	"github.com/pulseaiclub/lug/runtime"
)

// Value is a Lua value.
type Value = runtime.Value

// Env is a Lua environment (globals + standard library). Call Close when the
// host is done with the environment.
type Env = runtime.Env

// Library installs one library into an environment.
type Library = runtime.Library

// LoaderFunc compiles source for Lua's load, loadfile and dofile functions.
type LoaderFunc = runtime.LoaderFunc

// EnvOptions controls environment construction.
type EnvOptions = runtime.EnvOptions

// FrameToken is an allocation-free traceback cleanup token used by the
// interpreter when it enters and leaves a Lua frame.
type FrameToken = runtime.FrameToken

// Fn is the signature of every Lua callable.
type Fn = runtime.Fn

// Table is a Lua table.
type Table = runtime.Table

// Re-exported constructors and sentinels.
var (
	Nil   = runtime.Nil
	True  = runtime.True
	False = runtime.False
)

// Number returns a number value.
func Number(f float64) Value { return runtime.Number(f) }

// Int returns a number value from an int.
func Int(i int64) Value { return runtime.Int(i) }

// String returns a string value.
func String(s string) Value { return runtime.String(s) }

// Bool returns a boolean value.
func Bool(b bool) Value { return runtime.Bool(b) }

// TableVal wraps a table into a value.
func TableVal(t *Table) Value { return runtime.TableVal(t) }

// ValueOf converts a Go value to a Lua value: numbers, strings, booleans,
// tables and functions map onto their Lua kinds, everything else becomes
// userdata (fields and methods stay accessible from Lua).
func ValueOf(v any) Value { return runtime.Pack(v) }

// NewTable creates an empty table.
func NewTable() *Table { return runtime.NewTable() }

// NewTableCap creates an empty table with room for narr sequential values and
// nrec non-sequential keys, like lua_createtable. Presizing avoids repeated
// growth while the table is being filled. Hints ≤ 0 are ignored.
func NewTableCap(narr, nrec int) *Table { return runtime.NewTableCap(narr, nrec) }

// New creates an environment with the full standard library installed. Call
// env.Close when the host is done with it.
func New() *Env { return runtime.New() }

// NewCore creates an environment without standard libraries or a loader.
func NewCore() *Env { return runtime.NewCore() }

// NewWithLibraries creates an environment with exactly the supplied libraries.
func NewWithLibraries(libs ...Library) *Env { return runtime.NewWithLibraries(libs...) }

// NewWithLoader creates a full environment using loader for Lua-level loading.
func NewWithLoader(loader LoaderFunc) *Env { return runtime.NewWithLoader(loader) }

// NewWithOptions creates an environment from an explicit library list and
// loader. Use DefaultLibraries to start from the standard set.
func NewWithOptions(opts EnvOptions) *Env { return runtime.NewWithOptions(opts) }

// DefaultLibraries returns the libraries installed by New, in initialization
// order. The returned slice is independent and may be changed by the caller.
func DefaultLibraries() []Library { return runtime.DefaultLibraries() }

// Standard library installers. They can be passed to NewWithLibraries or
// combined with DefaultLibraries in a custom environment.
func BaseLibrary(env *Env)      { runtime.BaseLibrary(env) }
func StringLibrary(env *Env)    { runtime.StringLibrary(env) }
func TableLibrary(env *Env)     { runtime.TableLibrary(env) }
func MathLibrary(env *Env)      { runtime.MathLibrary(env) }
func OSLibrary(env *Env)        { runtime.OSLibrary(env) }
func IOLibrary(env *Env)        { runtime.IOLibrary(env) }
func CoroutineLibrary(env *Env) { runtime.CoroutineLibrary(env) }
func LoadLibrary(env *Env)      { runtime.LoadLibrary(env) }
func PackageLibrary(env *Env)   { runtime.PackageLibrary(env) }
func JSONLibrary(env *Env)      { runtime.JSONLibrary(env) }
func HTTPLibrary(env *Env)      { runtime.HTTPLibrary(env) }
func PkgLibrary(env *Env)       { runtime.PkgLibrary(env) }
func Base64Library(env *Env)    { runtime.Base64Library(env) }
func URLLibrary(env *Env)       { runtime.URLLibrary(env) }
func UTF8Library(env *Env)      { runtime.UTF8Library(env) }
func CryptoLibrary(env *Env)    { runtime.CryptoLibrary(env) }
func HexLibrary(env *Env)       { runtime.HexLibrary(env) }
func TimeLibrary(env *Env)      { runtime.TimeLibrary(env) }
func DebugLibrary(env *Env)     { runtime.DebugLibrary(env) }

// Bind exposes a Go function to Lua under a global name. The function is
// wrapped once at bind time; the call path is reflection-free afterwards
// only for Value-typed signatures — Go-typed signatures keep a small
// per-call conversion cost (see runtime.WrapFunc for accepted types).
func Bind(env *Env, name string, fn any) { env.Set(name, runtime.WrapFunc(fn)) }

// Expose wraps a Go value (struct, pointer, slice, map) as userdata under a
// global name. Exported struct fields and methods become accessible from
// Lua. Pass pointers so pointer-receiver methods are visible.
func Expose(env *Env, name string, v any) { env.Set(name, runtime.WrapValue(v)) }

// Call invokes a Lua value from Go, raising a *runtime.LuaError on failure.
func Call(env *Env, f Value, args ...Value) []Value { return runtime.Call(env, f, args) }

// CallErr is Call with Lua errors converted into a Go error instead of a
// panic. Use it when calling a Lua function obtained from the environment,
// e.g. a callback a script stored in a global.
func CallErr(env *Env, f Value, args ...Value) (rets []Value, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = runtime.WrapPanic(r)
		}
	}()
	return runtime.Call(env, f, args), nil
}

// Run executes a chunk (a Script's Fn, or any Lua function), converting Lua
// errors into a returned error. This is the main entry point for host programs.
func Run(env *Env, chunk Fn, args ...Value) (rets []Value, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = runtime.WrapPanic(r)
		}
	}()
	return chunk(env, args), nil
}

// MustRun is Run that panics on error.
func MustRun(env *Env, chunk Fn, args ...Value) []Value {
	rets, err := Run(env, chunk, args...)
	if err != nil {
		panic(err)
	}
	return rets
}

// Conversions for reading results.

// AsFloat returns the value as a float64.
func AsFloat(v Value) (float64, bool) { return runtime.ToNumber(v) }

// AsInt returns the value as an int64 when it is integral.
func AsInt(v Value) (int64, bool) {
	f, ok := runtime.ToNumber(v)
	if !ok || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

// AsString returns the value's string payload.
func AsString(v Value) (string, bool) {
	if v.IsString() {
		return v.Str(), true
	}
	return "", false
}

// AsBool returns the value's boolean payload.
func AsBool(v Value) (bool, bool) {
	if v.Kind() == runtime.KindBool {
		return v.BoolVal(), true
	}
	return false, false
}

// AsTable returns the value's table.
func AsTable(v Value) (*Table, bool) {
	t := v.Table()
	return t, t != nil
}
