# lug Best Practices

Practical guidance for script authors and Go hosts. Everything here follows
from how lug actually works — see `doc/types.md` for the type system details.

## 1. Writing scripts (Lua side)

### Annotate boundaries, infer the middle

Type inference is on by default and locks locals to inferred types. Put
annotations where values cross a boundary — function parameters, returns,
module interfaces — and let locals infer:

```lua
local function dist(a: Point, b: Point): number  -- annotate the signature
	local dx, dy = a.x - b.x, a.y - b.y          -- inferred, still checked
	return math.sqrt(dx * dx + dy * dy)
end
```

Once inferred, a local stays that type: `local n = 1; n = "two"` is a compile
error. Widen deliberately, never accidentally:

```lua
local n: number? = maybe()   -- permit nil explicitly
local v: any = dynamic()     -- opt out, locally and visibly
```

### Give host functions local signatures

Go globals are resolved at execution time, so the checker cannot see through
them. Introduce a typed local once and call through it — every use is then
checked:

```lua
local add: (number, number) -> number = hostAdd
local other: { run: () -> () } = require("scripts.other")  -- same trick for modules
```

`require` results are `any` (checking sees one file at a time); the annotation
is what makes the rest of the file checkable.

### Model data with records; know sealed vs unsealed

Tables written in annotations are **sealed** — undeclared fields are errors.
Tables built with `{...}` constructors are unsealed and grow silently. Prefer
aliases for structured data, and use singletons for string enums:

```lua
type Response = { status: number, body: string, headers: { [string]: string } }
type Method = "GET" | "POST" | "DELETE"
```

`type`/`export type` aliases support generics with defaults and recursion:

```lua
type Handler<T = string> = (T) -> boolean
type Tree = { value: number, children: { Tree } }
```

### Do not rely on narrowing

There is no flow-based narrowing: inside `if x ~= nil then`, `x` is still
`number?`. Assign to a fresh local if you need a non-optional view. The same
applies to metatables: operations on tables with metatables are not judged
statically.

## 2. Embedding (Go side)

### Compile once, run often

`DoString`/`DoFile` parse and check every call. For anything hot, compile once
and reuse the `Script` — it is an immutable `Fn` and can be stored, passed
around and run repeatedly:

```go
s, err := lug.CompileFile("scripts/init.lua") // syntax + type errors here
if err != nil {
	return err
}
rets, err := s.Run(env, lug.String("arg"))    // runtime errors here
```

Compile-time work (parsing, type checking, lowering) happens once; runs do
none of it.

### One `Env` per isolation boundary

`lug.New()` is one environment: globals plus the standard library. Give each
plugin, request or tenant its own `Env` when scripts must not see each other's
globals, and call `env.Close()` when done. An `Env` is single-goroutine — do
not share one across goroutines.

### Keep the boundary typed at both ends

- `Bind` functions, `Expose` values. Pass **pointers** to structs so both
  value- and pointer-receiver methods are visible from Lua; the object is
  shared, so changes made in Lua are visible in Go.
- End Go bindings with an `error` return. A non-nil error becomes a Lua error
  the script can catch with `pcall` instead of crashing the host:

```go
lug.Bind(env, "fetch", func(url string) (string, error) { ... })
```

- Read results with the generics — write the destination type once:

```go
hp, err := lug.Run1[float64](env, chunk)
n := lug.Get[float64](rets, 0)     // panics on mismatch: a host bug
n, ok := lug.GetOK[float64](rets, 0) // tolerant form
```

- Prefer `Run`/`CallErr` over `Call`: they convert Lua errors into Go errors
  instead of panicking. Reserve `MustRun` for setup paths where a failure
  should abort startup anyway.

### Check in CI, not in production

`CheckString`/`CheckFile` parse and check without running anything — wire them
into tests or a lint step so annotated scripts fail the build, not the deploy:

```go
errs, err := lug.CheckFile(path)
if err != nil {
	return err // syntax error
}
for _, e := range errs {
	t.Errorf("%s:%d: %s", path, e.Line, e.Msg)
}
```

Avoid `CompileUnchecked`. It exists as a compatibility route for the unchecked
AST interpreter; scripts running through it get no type checking.

## 3. Sandboxing untrusted scripts

lug is a library: the host decides what a script can reach.

- Start from what you need. `New()` installs everything; `NewCore()` installs
  nothing; `NewWithLibraries(lug.BaseLibrary(), lug.StringLibrary(), ...)`
  picks an exact set; `NewWithOptions` adds a loader and options.
- Remove capabilities like any other global:

```go
env.Set("http", lug.Nil)  // no network
env.Set("pkg", lug.Nil)   // no package installs
env.Set("os", lug.Nil)    // or strip single functions:
```

- `os.execute` and `io.popen` run shell commands; strip them individually from
  their tables if you keep `os`/`io`.
- `os.exit` terminates the process. Install an `ExitHook` to intercept it:

```go
env := lug.NewWithOptions(lug.EnvOptions{
	Libraries: lug.DefaultLibraries(),
	ExitHook:  func(code int) { /* report, drain, then exit */ },
})
```

## 4. Runtime concerns

### Cancellation

Blocking calls (`http.request`, `http.open`, `time.sleep`) follow the
environment's context:

```go
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()
env.SetContext(ctx) // set between calls; Env is single-goroutine
```

Cancelling aborts the in-flight call with a Lua error (`pcall` catches it).
A pure Lua loop cannot be interrupted — it runs until it returns, so bound
scripts you do not trust at the host level.

### Close what you open

File handles and HTTP responses have no finalizers. A script that opens files
must close them; a stream broken out of early needs `res:close()`; a server
needs `srv:close()` (safe to call twice). An `io.popen` handle nobody closes
leaves its child running until the environment's context ends. Close
suspended coroutines with `coroutine.close` — an abandoned one keeps its
goroutine parked.

### Numbers are float64

There is no integer type. `1//2` is `0.0`, bitwise operators follow Lua 5.4's
float semantics, and `string.pack`/`string.unpack` accept integer widths of at
most 8 bytes. When a binding needs a Go `int`, remember the value must be
integral or the conversion fails.

### JSON

- Build arrays with `json.array()` (or `json.array(t)`) so an empty table
  encodes as `[]` instead of `{}`.
- Distinguish `json.null` from `nil`: `nil` means the field is absent, and
  `json.encode` drops it.
- Numbers must be finite; functions, userdata, sparse and mixed tables raise
  errors that name the value.

### Error handling

`xpcall(f, debug.traceback)` is the standard handler: error messages carry no
line information, but the traceback names functions and call lines. Guard
failures from typed locals and annotated calls are ordinary Lua errors —
`pcall` catches them, including on calls made from Go.

## 5. Performance notes

- Specialize the hot path: compile once, run many. The VM keeps uncaptured
  locals in registers and specializes numeric arithmetic.
- Prefer plain scalar bindings: `Bind` uses direct Go adapters for common
  signatures (including `func(float64, float64) (float64, error)`); exotic
  signatures fall back to reflection.
- Avoid `v.Closure()`: accessing it permanently switches that closure off its
  specialized call paths.
- Measure execution separately from compilation:

```sh
go test ./internal/interp -run '^$' -bench . -benchmem   # AST vs VM
go test . -run '^$' -bench GoBind -benchmem              # 10k bound calls
```
