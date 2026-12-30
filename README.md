# lug

[![ci](https://github.com/pulseaiclub/lug/actions/workflows/ci.yml/badge.svg)](https://github.com/pulseaiclub/lug/actions/workflows/ci.yml)

Lua as a **Go library**. Import it, hand it a script, run it: source is parsed,
type-checked, lowered to IR and executed by a VM at run time. There is no
build step, generated code or Go toolchain in the loop. lug is not a command
and ships no binary — the API is the product.

- **Lua 5.4 syntax** — closures, metatables, varargs, coroutines, `goto`,
  integer division, bitwise operators, `<const>` attributes.
- **Luau-style types** — static checking and primitive inference by default,
  with `any` for dynamic boundaries.
- **Typed Go interop** — bind any Go function, expose any Go value; fields and
  methods stay reachable from Lua. Common scalar signatures bypass reflection.
- **Embedding** — run Lua directly inside the Go process, with one environment
  per script and explicit host APIs exposed through `Bind` and `Expose`.
- **Zero dependencies** — standard library only.

```go
env := lug.New()
lug.Bind(env, "log", func(msg string) { fmt.Println(msg) })
lug.Expose(env, "player", &Player{HP: 100})

if _, err := lug.DoFile(env, "scripts/init.lua"); err != nil {
	log.Fatal(err) // syntax and runtime errors arrive as a Go error
}
```

## Install

```sh
go get github.com/pulseaiclub/lug
```

```go
import "github.com/pulseaiclub/lug"
```

## Quick start

```go
package main

import (
	"fmt"
	"log"

	"github.com/pulseaiclub/lug"
)

type Player struct{ HP float64 }

func main() {
	env := lug.New() // globals + standard library
	defer env.Close()

	lug.Bind(env, "damage", func(n float64) {        // any Go function
		fmt.Println("taking", n, "damage")
	})
	lug.Expose(env, "player", &Player{HP: 100})      // any Go value

	rets, err := lug.DoString(env, `
		local damage: (number) -> () = damage
		local hp: number = player.HP
		local amount = 25 -- inferred number
		damage(amount)
		player.HP = hp - amount
		return "done", player.HP
	`)
	if err != nil {
		log.Fatal(err) // syntax, type or runtime error
	}

	fmt.Println(lug.Get[string](rets, 0), lug.Get[float64](rets, 1))
}
```

`lug.New()` is one environment. Use a new one per script when scripts must not
see each other's globals.

## Type annotations

**Type inference and checking run by default. Writing annotations is optional.**
Use annotations for function signatures, Go inputs and module interfaces.
Let lug infer locals from literals, expressions and known return types.
`Compile` returns a `TypedCompileError` on a mismatch before the script runs.
Use `CheckString` or `CheckFile` to inspect diagnostics without executing code:

```go
errs, err := lug.CheckString(src, "plugin.lua")
if err != nil {
	return err // a syntax error, not a type error
}
for _, e := range errs {
	fmt.Printf("plugin.lua:%d: %s\n", e.Line, e.Msg)
}
```

The surface follows Luau: annotations on locals, parameters, returns and
loop variables; `type` / `export type` aliases with generic parameters and
defaults; unions `A | B`, optionals `T?`, intersections `A & B`; tables as
records `{ x: number }`, dictionaries `{ [string]: number }` or arrays
`{ number }`; function types `(number, string?) -> boolean` with varargs
`...number`; singletons `"get" | "set"`; `typeof(expr)`; and generic
functions `<T>(T) -> T`, instantiated at each call.

```lua
type Point = { x: number, y: number }
type Handler<T = string> = (T) -> boolean
type Tree = { value: number, children: { Tree } }  -- recursive aliases work

local function dist(a: Point, b: Point): number
	local dx, dy = a.x - b.x, a.y - b.y -- both inferred as number
	return math.sqrt(dx * dx + dy * dy)
end

local distance = dist({x = 0, y = 0}, {x = 3, y = 4}) -- inferred number
-- distance = "far" -- compile error, even without an annotation

local m: "read" | "write" = "read"
local leaf: Tree = { value = 1, children = {} }
```

`Compile`, `DoString`, `DoFile` and the default Lua loader all check types.
A local initialized with a known number, string or boolean keeps that type:
`local n = 1; n = "two"` is a compile error. Write `local n: number? = 1`
to permit `nil`, or use `any` for intentionally dynamic code. An uninitialized
`local n: number` reads as `number?` until assigned. Standard-library calls
are checked against known signatures. Use `CompileUnchecked` to run legacy
Lua through the AST interpreter without these checks.

Go globals are resolved at execution time. To check calls to a host function,
introduce a local signature, e.g. `local add: (number, number) -> number = hostAdd`.
The VM checks outer value kinds on typed local stores, known record field
accesses and annotated Lua function arguments and results, including calls
from Go. These errors are catchable with `pcall`. Importing a table does not
validate its contents recursively. Function signatures, singleton values and
generic constraints are checked statically, not at runtime.

A compiled script checks through the same pass: `s.TypeCheck()`. Run
`go run ./examples/types` to see the checker report on an annotated script.

## Embedding API

```go
env := lug.New()

// Go function -> Lua function. Any signature; a final error return becomes a Lua
// error that pcall can catch. Slices, arrays and maps convert from tables.
lug.Bind(env, "half", func(n float64) (float64, error) { return n / 2, nil })
lug.Bind(env, "sum", func(xs []float64) float64 { ... })

// Go value -> Lua userdata. Fields use their Go names, methods work with `:`.
// Changes made in Lua are visible in Go: it is the same object.
lug.Expose(env, "player", &Player{HP: 100})

// Run code from a string, or from a file.
rets, err := lug.DoString(env, `local hp: number = player.HP; return hp`)
rets, err = lug.DoFile(env, "scripts/init.lua")
```

Compile once, run often — from any number of goroutines:

```go
s, err := lug.CompileFile("scripts/init.lua") // syntax or type error at compile time
if err != nil {
	return err
}
rets, err := s.Run(env, lug.String("arg"))    // runtime error
```

A compiled script is an ordinary `lug.Fn`, so it can be stored in a table, passed
to another script, or wrapped in a coroutine. Calling Lua from Go:

```go
f := env.Get("answer")                        // a global the script defined
rets, err := lug.CallErr(env, f, lug.Number(5))
```

Results are read with generic helpers, so the destination type is written once:

```go
hp, err := lug.Run1[float64](env, Chunk_score)  // a chunk that returns one value
n := lug.Get[float64](rets, 0)                  // panics on a shape mismatch
n, ok := lug.GetOK[float64](rets, 0)            // tolerant form
xs, err := lug.Slice[float64](lug.TableOf([]float64{1, 2}))
p, ok := lug.Userdata[Player](env.Get("player")) // unwrap Expose'd Go data
env.Set("count", lug.ValueOf(42))                // Go primitives -> Lua values
```

Supported `As[T]` / `Get[T]` types: `Value`, `float64`, `int64`, `int`, `string`,
`bool`, `*Table`. `Bind` and `Expose` stay `any`-typed on purpose: a Lua binding
may take any number of parameters of any types, and Go's type sets cannot express
"any function signature".

`example_test.go` holds runnable examples for `Bind`, `Expose` and `Script`;
`go test` checks their output, so they cannot drift.

## Loading scripts and modules from Lua

Importing `lug` installs the typed VM loader for `load`, `loadfile`, `dofile`
and `require`:

```lua
local chunk, err = load("local n: number = 6; return n * 7")
if not chunk then error(err) end       -- syntax or type error
print(chunk())                          --> 42
print(dofile("scripts/other.lua"))      -- runs a file, returns its results
print(loadfile("scripts/other.lua"))    -- compiles, does not run
local other: { run: () -> () } = require("scripts.other") -- loads once
```

`require(name)` walks `package.searchers`: the `package.preload` table first,
then `package.path`. The default path is `./?.lua;./?/init.lua`. Dots in a
module name become path separators. The first value returned by a module is
cached in `package.loaded[name]`; a module with no return value is cached as
`true`.

## Packages

The `pkg` library installs packages written for lug while a script runs, so
a plugin carries its own dependencies. Packages come from a git remote or an
archive (zip / tar.gz; a local path works the same way and is the dev loop):

```lua
pkg.add{ url = "github:you/my-plugin", tag = "v1.0.0" }   -- needs the git binary
pkg.add{ url = "git+https://example.com/repo.git", branch = "main" }
pkg.add{ url = "https://example.com/lib-1.2.zip" }        -- zip / tar.gz
pkg.add{ url = "/home/you/work/my-plugin", tag = "v1.0.0" } -- dev loop

local plugin: { greet: (string) -> string } = require("my-plugin")
print(plugin.greet("lug"))
```

A package is a repository with a rockspec at its root (name, version,
dependencies, build) and its modules under `src/` — `examples/publish-plugin`
scaffolds one, and `examples/mapreduce/mr` is a complete one (map/reduce in
pure Lua). Every package declares `lug >= x.y`, checked against the
running lug's version at install time and never fetched; a plugin needing a
newer dialect refuses on an older lug. Packages that carry no lug dependency
(or declare a `lua` interpreter dependency instead, luarocks-style) are
refused — lug installs only packages written for lug. Native code (C modules,
`make`/`cmake` backends) is refused the same way.

Dependency constraints follow the LuaRocks syntax (`>=`, `>`, `<=`, `<`,
`==`, `~=`, `~>`; comma-separate for a range). String dependencies resolve
against what is already installed; table dependencies carry their own source:

```lua
dependencies = {
   "lug >= 0.1",
   mathx = { url = "github:you/mathx", tag = "v1.1.0-1" },
}
```

Everything lands in one install tree per project, `<cwd>/.lug` by default,
with a `lug.lock` beside it recording exact versions, sources, hashes and
dependency edges — reproducible, and the basis for pruning:

```lua
local installed: { [string]: string } = pkg.list() -- { myplugin = "1.0.0-1" }
pkg.remove("myplugin")           -- refuses while another package needs it
pkg.root("/path/to/tree")        -- default <cwd>/.lug
pkg.path()                       -- rebuild package.path from the tree
```

`pkg.remove` prunes the removed entrypoint's now-orphaned dependencies but
keeps anything another package still needs. Every installed package exposes
its modules through `package.path`, so `require` sees them immediately.

A host that must not let scripts install packages removes the global, like
any other network-touching one:

```go
env.Set("pkg", lug.Nil) // this environment cannot install packages
```

`examples/publish-plugin` scaffolds, publishes and consumes a plugin:
`go run ./examples/publish-plugin`.

```lua
-- lib/mathx.lua
local M = {}
function M.add(a: number, b: number): number return a + b end
return M
```

```lua
package.path = "./lib/?.lua;" .. package.path
local mathx: { add: (number, number) -> number } = require("mathx")
return mathx.add(20, 22)
```

Go can provide an in-memory module through `package.preload`:

```go
lug.Bind(env, "install_mathx", func() {
	// The Lua side can assign package.preload.mathx directly as well.
})
```

For a custom environment, include `LoadLibrary`; it installs `load`,
`loadfile`, `dofile`, `package` and `require` when a loader is available.

`examples/embed` is a complete plugin host: it walks a directory, gives every
script its own environment, calls `on_load` / `on_tick` / `on_unload` hooks, and
keeps a broken script from affecting the others.

The library runs inside the host process. Create one `lug.Env` per plugin when
plugins need separate global state, and expose only the editor APIs each plugin
should call with `Bind` and `Expose`. A plugin that needs third-party code
declares it with the package manager (see "Packages" below).

## Beyond the standard library

Next to Lua's own library, `lug.New()` installs `json`, `http`, `base64`,
`url`, `crypto`, `hex` and `time`, which is what a script that talks to an
API — a model provider, a webhook, a token endpoint — needs. They are
ordinary globals; a host that does not want scripts on the network removes
one:

```go
env.Set("http", lug.Nil) // this environment cannot make requests
```

The file-touching parts of the standard library are opt-out the same way:
remove `io` and `os` entirely, or strip single functions from their tables
(`os.exit` terminates the process; see `EnvOptions.ExitHook` below for a
controlled replacement). `os.execute` and `io.popen` run shell commands, so a
host that must keep a script off the system strips them the same way.

### `json`

```lua
local text = json.encode{ model = "gpt", stream = true, tools = json.array() }
-- {"model":"gpt","stream":true,"tools":[]}
local payload: { model: string, stream: boolean, tools: {string} } = json.decode(text)
print(payload.model, payload.stream)
```

- A table with a dense 1-based array part encodes as a JSON array, string keys
  as an object (in insertion order), and an empty table as `{}`. `json.array()`
  — or `json.array(t)`, which marks `t` — makes a table an array, so an empty
  one stays `[]`.
- `json.null` is JSON's null, distinct from Lua's `nil` (which means the field
  is absent): `json.decode` yields it for `null`, `json.encode` turns it back
  into `null`, and `value == json.null` tests for it.
- Numbers are `float64` and must be finite. A table that mixes array items and
  string keys, a sparse table, a self-containing table, and functions or
  userdata all raise an error that names the value.
- `json.decode` raises a Lua error with the line and column of bad input.

### `http`

`http.request` performs a buffered request and returns the response as a table:

```lua
type Response = { status: number, status_text: string, body: string }
local res: Response = http.request{
  url = "https://api.example.com/v1/chat/completions",
  headers = { Authorization = "Bearer " .. key },
  json = { model = "m", stream = false, messages = messages },
  timeout = 30,
}
if res.status ~= 200 then error(res.status_text .. ": " .. res.body) end
local reply: { choices: {any} } = json.decode(res.body)
```

- `options`: `url` (required); `method` (default `GET`, or `POST` once a body is
  given); `headers`, a table of strings; `body` (a string) or `json` (a Lua
  value, encoded, with `content-type: application/json` added when the headers
  set none); `timeout` in seconds (default 60).
- The result holds `status` (a number), `status_text` and `headers`. Header
  names are stored lowercased and looked up case-insensitively, so
  `res.headers["Content-Type"]` and `res.headers["content-type"]` are the same
  entry. A status above 299 is a response, not an error: only transport
  failures, bad options and cancellation raise.

`http.open` returns the response before its body is read, for streams such as
model output:

```lua
type Event = { event: string, data: string, id: string? }
type Choice = { delta: { content: string? } }
local res = http.open{ url = url, headers = headers, json = body }
for event: Event in res:sse() do
  if event.data == "[DONE]" then break end
  local chunk: { choices: {Choice} } = json.decode(event.data)
  emit{ content = chunk.choices[1].delta.content }
end
res:close() -- an early break releases the connection
```

The response table carries `status`, `status_text` and `headers`, and these
methods (callable as `res:read()` or `res.read()`):

| Method | Does |
| --- | --- |
| `res:read()` | read the rest of the body as a string (`""` after the end) |
| `res:read(n)` | read up to `n` bytes (`""` after the end) |
| `res:lines()` | iterate over the body's lines, line endings stripped |
| `res:sse()` | iterate over Server-Sent Events, each `{event, data, id?}` |
| `res:close()` | release the connection before the body ends |

The iterators release the body at the end of the stream; a script that breaks
out early calls `res:close()`. Reading after an early close raises instead of
looking like an empty body.

`http.sse` is the common case in one call: it opens the stream, checks the
status and content type, and calls `on_event` for every event until the stream
ends or the callback returns `false`:

```lua
type Event = { event: string, data: string, id: string? }
http.sse({ url = url, headers = headers, json = body }, function(event: Event): boolean
  if event.data == "[DONE]" then return false end
  local chunk: { choices: {any} } = json.decode(event.data)
  emit(chunk)
  return true
end)
```

A non-2xx status, or a content type other than `text/event-stream`, raises with
a snippet of the body — what a wrong URL or a bad key usually answers with.
Event parsing follows the EventSource rules: a blank line ends an event,
multi-line `data:` joins with `\n`, `event:`/`id:`/comments (`:`) are handled,
and an event still pending at end of stream is dispatched rather than dropped.
An unnamed event is `"message"`.

`examples/http` runs all of this against a local server the host starts, so it
works offline: `go run ./examples/http`.

#### `http.serve`

`http.serve` binds a local port so a script can receive what it sent a browser
out to fetch — an OAuth callback on `http://localhost:<port>/...` — or wait for
a webhook delivery:

```lua
local srv = http.serve{ host = "127.0.0.1", port = 1455 }
print("open http://localhost:" .. srv.port .. "/auth/callback")

type Request = { method: string, path: string, body: string }
local req: Request?, err: string? = srv:next(300) -- wait up to 5 minutes
if req then
  -- req.method, req.path, req.query (decoded), req.headers (lowercased
  -- names, looked up case-insensitively), req.body, req.remote_addr
  srv:reply(req, "<h1>Signed in</h1>")  -- a body string is a 200 HTML page
end
srv:close()
```

- `options`: `host` (default `127.0.0.1`) and `port` (default `0`, the OS
  picks one and `srv.port` carries the real number).
- `srv:next([timeout])` blocks until one request arrives and returns it, or
  returns `nil` plus a reason — `"timeout"`, `"closed"` after `srv:close()`,
  or `"canceled"` when the environment's context is cancelled. Requests arrive
  one at a time: the next one queues until the script takes it.
- `srv:reply(req, response)` answers the request; the response is a body
  string (200, HTML) or a table `{ status, headers, body }`. It returns
  `true` once the response was written, or `nil` plus a reason
  (`"request already answered"`, `"client closed the connection"`). Reply
  before taking the next request, so keep-alive connections stay ordered.
- `srv:close()` stops accepting and releases the connections; it is fine to
  call twice.

### `base64` and `url`

| Function | Does |
| --- | --- |
| `base64.encode(s)` / `base64.decode(s)` | standard alphabet, padded; decode takes unpadded input and ignores line breaks |
| `base64.url_encode(s)` / `base64.url_decode(s)` | URL-safe alphabet, unpadded (data URLs, JWTs) |
| `url.escape(s)` / `url.unescape(s)` | percent-encode/decode with a space as `%20` (path segments, values) |
| `url.query_escape(s)` / `url.query_unescape(s)` | form encoding with a space as `+` |
| `url.query(t)` | table to query string: `{a = "1", list = {"x", "y"}}` is `a=1&list=x&list=y`; keys sorted |
| `url.parse(s)` | `{scheme, host, port, path, query, fragment, user}` |
| `url.parse_query(s)` | query string to a table of decoded values (a repeated key keeps its last) |

### `crypto`, `hex` and `time`

| Function | Does |
| --- | --- |
| `crypto.md5(s)` / `crypto.sha1(s)` / `crypto.sha256(s)` | lowercase hex digest |
| `crypto.hmac_md5(key, msg)` / `crypto.hmac_sha1(...)` / `crypto.hmac_sha256(...)` | lowercase hex HMAC — webhook signatures, JWT signing |
| `crypto.random_bytes(n)` | n secure-random bytes (`crypto/rand`), up to 1 MiB |
| `hex.encode(s)` / `hex.decode(s)` | lowercase hex; decode accepts any case |
| `time.now()` / `time.now_ms()` | Unix seconds (float, sub-second) / milliseconds |
| `time.sleep(sec)` | pause the script; follows the Env context, so cancelling it aborts the wait |

`crypto` and `hex` are what a webhook consumer needs to verify an HMAC-SHA256
signature: `crypto.hmac_sha256(secret, payload) == hex.encode(header)`.
`examples/webhook` runs the whole consumer checklist — signature, tamper
rejection, freshness — against a delivery the host signs, offline:

```sh
go run ./examples/webhook
```

### Cancellation

Blocking calls follow the environment's context, which a host sets before
entering Lua:

```go
ctx, cancel := context.WithCancel(context.Background())
defer cancel()
env.SetContext(ctx) // returns the previous context, to restore afterwards
```

Cancelling the context aborts an in-flight request, stream or `time.sleep`:
the blocked Lua call returns an error (a `pcall` catches it) and the response
body stops. The `Env` is single-goroutine, so call `SetContext` between
calls, not from another goroutine.

`os.exit` normally terminates the whole process, like standard Lua. A host
that must survive a script calling it sets `ExitHook` when building the
environment:

```go
env := lug.NewWithOptions(lug.EnvOptions{
	Libraries: lug.DefaultLibraries(),
	ExitHook:  func(code int) { /* drain workers, report, then exit */ },
})
```

## What is supported

The whole language: `if`/`while`/`repeat`/numeric and generic `for`, `goto` and
labels, `break`, multiple assignment and multiple returns, varargs, closures with
shared upvalues, table constructors with all field forms, method definitions and
calls, `and`/`or` returning operands, integer division `//`, bitwise
`& | ~ << >>`, and `<const>` (parsed and enforced as read-only).

Standard library: `print`, `type`, `tostring`, `tonumber`, `error`, `pcall`,
`xpcall`, `assert`, `select`, `next`, `pairs`, `ipairs`, `rawget`, `rawset`,
`rawequal`, `rawlen`, `setmetatable`, `getmetatable`, `collectgarbage`, `load`,
`loadfile`, `dofile`; `string` (including a full pattern matcher, `format`
and the binary `string.pack`/`string.unpack`/`string.packsize`), `table`,
`math`, `os` (time/date/clock/difftime/getenv plus `remove`, `rename`,
`tmpname`, `exit` and `execute`), `io` (`open`, file handles with `read`,
`write`, `lines`, `seek`, `flush`, `close`, and `io.lines`, `io.read`,
`io.write`, `io.input`, `io.output`, `io.tmpfile`, `io.popen`), `coroutine`,
`utf8` (`char`, `codepoint`, `len`, `offset`, `charpattern`, with Lua's 1-6
byte sequence widths), and `debug.traceback`; plus `json`, `http`, `base64`,
`url`, `crypto`, `hex`, `time` and `pkg` (the package manager).

`debug.traceback([message [, level]])` reports the running call chain —
function names, the chunk they came from and the line of each call — which is
the usual `xpcall(f, debug.traceback)` handler. Error messages themselves
still carry no position information.

`examples/stdlib` runs a tour of these additions offline (`go run
./examples/stdlib`), and `examples/files` works through the file-handle
library in a directory the host creates and deletes (`go run
./examples/files`).

### Numbers

Numbers are `float64` only, like Lua 5.1: `1/2` is `0.5`, `1//2` is `0.0`, and
`//`/`%`/bitwise operators follow Lua 5.4's float semantics. Statically known
strings are not numbers: use `tonumber` for explicit conversion. Dynamic
operands and unchecked scripts retain Lua's runtime coercion.

## Performance

Compile once and reuse the script. The VM specializes numeric arithmetic,
keeps uncaptured locals in registers and allocates separate cells for captured
bindings. For one or two arguments and a single result, Lua closures can
pass values on the Go stack. Calls that expand multiple results retain the
normal Lua calling convention.

`Bind` selects direct Go adapters for common signatures, including
`func(Value, Value) Value` and `func(float64, float64) (float64, error)`.
A non-nil error still raises a Lua error. Other signatures fall back to
Go reflection. No FFI, cgo or native Lua installation is needed.
Use `v.Type() == "function"` to inspect a callable. Accessing `v.Closure()`
exposes a mutable `Fn` and permanently switches that closure to regular calls.

Measure execution separately from compilation:

```sh
go test ./internal/interp -run '^$' -bench . -benchmem  # AST vs VM
go test . -run '^$' -bench GoBind -benchmem             # 10k bound calls
```

## Layout

```
lug.go                 public embedding API (Bind, Expose, ValueOf, CallErr, ...)
check.go               public type-checking API (CheckString, CheckFile, Script.TypeCheck)
script.go              Compile / CompileFile / DoString / DoFile
generic.go             As / Get / Run1 / Slice / TableOf / Userdata helpers
internal/lexer         Lua 5.4 lexer
internal/ast           surface AST
internal/parser        recursive-descent parser with precedence climbing
internal/types         the Luau-style type system (annotations, aliases, checker)
internal/compile       checked AST to typed register instructions
internal/ir            immutable instructions and function prototypes
internal/vm            register VM and runtime type guards
internal/interp        the unchecked AST interpreter oracle
internal/pkgmgr        the package manager engine (registry, resolver, install tree)
runtime/               values, tables, closures, metatables, stdlib, coroutines
examples/embed         run-time plugin host with per-script environments
examples/coroutines    the coroutine library: generators, close, host yields
examples/mapreduce     the mr package (rockspec + src) and its demo script
examples/http          the http library against a local server
examples/publish-plugin  scaffold, publish (git + tag) and consume a plugin
examples/stdlib        tour of the new standard-library pieces
examples/files         the io library's file handles in a scratch directory
examples/types         the type checker reporting on an annotated script
examples/webhook       HMAC-SHA256 verification with crypto, hex and time
```

Only the root package, `runtime` and the `examples` are public API; everything
under `internal/` may change without notice. The VM, unchecked AST interpreter
and runtime are separate on purpose: the runtime knows nothing about the AST,
and both execution paths use the same exported runtime API. A `Script` is just
an `Fn`, which is why Lua functions, Go functions and library functions are
interchangeable. `CompileUnchecked` is an explicit compatibility route for the
AST oracle; it is not used by default compilation or runtime loading.

## Testing

```sh
go test ./...
go test -race ./...
go test ./internal/interp -bench . -run xxx
```

`internal/interp/testdata` holds scripts plus golden stdout (`.want`) or an
expected error message (`.wanterr`). They cover closures and shared upvalues,
metatables, varargs, multiple-assignment order, `goto`, coroutines, error
propagation, numeric/bitwise semantics and the standard library — including the
cases that are easy to get wrong, such as `i, t[i] = 2, 99` (which must write
t[1]`) and closures capturing a loop variable.

## Release

This repository publishes the Go module from version tags. Create and push a
semver tag to run the release workflow and make the version available through
the Go module proxy:

```sh
git tag v0.1.0
git push origin v0.1.0
```

Use an existing `v*` tag in the GitHub Actions `release` workflow when a manual
release is needed. The workflow runs `go vet ./...` and `go test ./...`, then
creates a GitHub Release with generated notes.

## Limitations

- Numbers are `float64` only; there are no 64-bit integers.
- Coroutines are goroutine-backed: `coroutine.yield` works across nested Lua
  calls, through `pcall`, and from host functions the coroutine body calls.
  A suspended coroutine parks its goroutine until the next resume;
  `coroutine.close` reclaims it, but an abandoned suspended coroutine keeps
  its goroutine parked.
- `load` accepts string chunks only, not reader functions.
- Error messages carry no line numbers; `debug.traceback` names functions and
  call lines instead.
- Type checking sees one file at a time: `require`d modules are `any`, and
  refinements like narrowing `if x then` are not applied. Metatables make
  operators on tables legal, so they stay unchecked.
- No `_ENV`/`setfenv` rebinding.
- A running Lua call cannot be interrupted: the `http` library and `time.sleep`
  follow the environment's context, but a pure Lua loop runs until it returns.
- File handles have no finalizers: a script that opens files must close them
  (the `io.lines` iterator closes its file at the end of input). An
  `io.popen` handle nobody closes leaves its child running until the
  environment's context ends, which kills it. Cancelling kills only the
  shell itself, so a child it spawned in the background outlives the
  cancellation, like `system()` in C.
- The package manager installs pure-Lua packages only; rocks with C modules
  or `make`/`cmake` backends are refused.
- `string.pack`/`string.unpack` accept integer widths of 1-8 bytes, since wider
  values cannot round-trip through a `float64` number.

## License

MIT
