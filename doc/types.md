# The lug Type System

lug's type system has two layers: a **dynamic runtime value model** (the
`runtime` package) and a **static Luau-style checker** (`internal/types`).
Source is parsed, type-checked, lowered to IR and executed by a VM — checking
is a mandatory gate on the default compile pipeline, not an optional tool.

```
parser.Parse ──► types.Analyze (mandatory gate) ──► compile ──► ir ──► vm
                    │
                    └─► also runnable standalone: lug.CheckString / CheckFile
```

The default path: `internal/compile.Compile` (`compile.go`) calls
`types.Analyze` first and returns `*TypedCompileError` without generating code
when there are type errors. `internal/interp` is the retained unchecked AST
interpreter, used only by the explicit `CompileUnchecked` compatibility route.

---

## 1. Runtime values (dynamic typing)

### 1.1 The eight value types

The `Kind` enum in `runtime/value.go` defines every runtime type, matching Lua:

| Kind | Lua name | Go representation |
| --- | --- | --- |
| `KindNil` | `nil` | zero `Value{}` (`runtime.Nil`) |
| `KindBool` | `boolean` | inline `num float64` (0/1) |
| `KindNumber` | `number` | inline `num float64` |
| `KindString` | `string` | immutable Go `string` |
| `KindTable` | `table` | `ptr` → `*Table` (`runtime/table.go`) |
| `KindFunction` | `function` | `ptr` → `*Closure` (`runtime/call.go`) |
| `KindUserdata` | `userdata` | `ptr` → `*Userdata` (wraps any Go value) |
| `KindThread` | `thread` | `ptr` → `*Coroutine` |

Key points:

- `Value` is a tagged union (`Value` in `runtime/value.go`): numbers and
  booleans are stored inline and never allocate; strings are native Go
  strings; everything else is a pointer. The zero value is `nil`.
- **Every number is a `float64`** — there is no 64-bit integer storage
  (Lua 5.1 / LuaJIT numeric semantics with Lua 5.4 syntax and operator
  semantics). `//`, `%` and the bitwise operators follow Lua 5.4's float
  semantics. `runtime.Int(i int64)` also just converts to `float64`.
- Table internals (`Table` in `runtime/table.go`): a dense 1-based array part
  `arr []Value` plus a hash part.
- Truthiness (`Truth`): only `nil` and `false` are falsy.
- Equality: `RawEqual` is primitive equality (no metamethods); plain `==` goes
  through `__eq`.

### 1.2 `type()` and `tostring`

- `type(x)` cannot be overridden by metatables: `baseType` in
  `runtime/lib_base.go` returns `Kind.String()` directly; there is no
  `__name`/`__type` support.
- `tostring` can be overridden with `__tostring` (`runtime/call.go`); the bare
  `runtime.ToString` does not invoke metamethods. Numbers format as `%.14g`
  with C-style `inf`/`nan`/`-inf` spellings (`NumToStr`).

---

## 2. The static layer (Luau style)

### 2.1 The type data model

`Type` in `internal/types/type.go` is the checker's type representation and is
immutable once built. The `Kind` enum:

```
KNil  KNumber  KString  KBoolean  KThread  KTable  KFunction
KUnion  KInter
KStrSingleton ("get")  KBoolSingleton (true/false)
KAny  KUnknown  KNever  KError (error recovery: compatible with everything, silent)
KRef (lazy alias reference)  KGeneric (type variable T)
KVariadic (type pack ...number / generic pack a...)  KPackLit (explicit pack)
```

A table type carries `Props` (named fields in declaration order), an
`Indexer` (`[K]: V` mapping) and a `Sealed` flag; a function type is a `Func`
(fixed parameters, optional variadic tail, return list, optional return pack,
`HasSelf`).

### 2.2 Annotation syntax

Annotations are inline syntax (there are no `--: type` comment annotations)
and may appear on locals, function parameters, returns and loop variables.
The grammar is documented at the top of `internal/parser/types.go`:

```
Type         ::= [ '|' | '&' ] SimpleType { '|' SimpleType | '&' SimpleType | '?' }
SimpleType   ::= 'nil' | 'true' | 'false' | String | 'typeof' '(' expr ')'
               | Name['.'Name]['<' args '>'] | TableType | FunctionType
FunctionType ::= ['<' vars '>'] '(' [TypeList] ')' '->' ReturnType
ReturnType   ::= Type | TypePack | '(' [TypeList] ')'
TypePack     ::= '...' Type | Name '...'
```

The full set of type constructors:

| Constructor | Syntax | Notes |
| --- | --- | --- |
| Primitives | `nil` `boolean` `number` `string` `thread` | |
| Singletons | `true` `false` `"get"` | string / boolean literal types |
| Gradual | `any` `unknown` `never` | `any`/`unknown` accept everything silently |
| Union | `A \| B` | the `?` suffix is sugar: `T?` = `T \| nil` |
| Intersection | `A & B` | `\|` and `&` cannot mix; wrap parts in parentheses |
| Record | `{ x: number, y: number }` | named fields |
| Dictionary | `{ [string]: number }` | indexer |
| Array | `{ number }` | sugar, = `{ [number]: number }` |
| Literal keys | `{ ["key"]: T }` | |
| Function | `(number, string?) -> boolean` | `->` is right-associative |
| Varargs | `...number`, generic pack `a...` | returns can pack too: `-> (T, ...string)` |
| Alias | `type X = ...` / `export type X = ...` | generic parameters with defaults |
| Generic function | `<T>(T) -> T` | instantiated at each call |
| typeof | `typeof(expr)` | takes the inferred type of an expression |

```lua
type Point = { x: number, y: number }
type Handler<T = string> = (T) -> boolean
type Tree = { value: number, children: { Tree } }  -- recursive aliases work

local function dist(a: Point, b: Point): number
	local dx, dy = a.x - b.x, a.y - b.y -- both inferred as number
	return math.sqrt(dx * dx + dy * dy)
end

local m: "read" | "write" = "read"          -- singleton union
local f: <T>(T) -> T = function(x) return x end
```

Recursive aliases work through lazy references: a `KRef` (`Ref`) resolves the
alias body on demand and keeps its inner self-reference lazy. `subst`
(`type.go`) detects direct and alternating cycles (`type A = {b: B} type B =
{a: A}`) with reference keys on the resolution path; alias expansion is capped
at `maxSubstDepth = 64` and falls back to `any` beyond that.

### 2.3 Sealed vs unsealed tables

- **Tables in annotations are sealed**: reading or writing an undeclared
  field is a type error.
- **Types built from table constructors `{...}` are unsealed**: they grow
  silently, matching Lua's habits.

---

## 3. Inference rules

- Locals are inferred from literals, expressions and known return types.
  Inference locks in: `local n = 1; n = "two"` is a compile error.
- Loosen with an annotation when you mean it: `local n: number? = 1`, or use
  `any` for intentionally dynamic code.
- An uninitialized `local n: number` reads as `number?` until assigned.
- Unknown host globals, `require` results and `json.decode` results are `any`;
  `setmetatable`'s return is deliberately `any` (metatables can make any
  operation on tables legal, so it is not judged statically).
- Standard-library calls are checked against the signature table in
  `internal/types/builtins.go`; signatures that are not listed fall back to
  `any` overall.
- There is no flow-based narrowing: inside `if x ~= nil then`, `x` is not
  narrowed to non-nil.
- Generics are instantiated at each call site; `assert` is the only builtin
  whose return type carries its argument's type.

---

## 4. When checking happens

| Entry point | Behavior |
| --- | --- |
| `lug.Compile` / `CompileFile` / `DoString` / `DoFile` | parse + mandatory type check; failures return `*TypedCompileError` |
| Lua-side `load` / `loadfile` / `dofile` / `require` | the default loader runs the same pipeline |
| `lug.CheckString(src, name)` | parse + check only, never runs (`check.go`); a parse error is the error return, type errors come back in source order in the slice |
| `lug.CheckFile(path)` | same, reading a file |
| `(*lug.Script).TypeCheck()` | strictly compiled scripts have no diagnostics; unchecked scripts are analyzed from their retained AST |
| `lug.CompileUnchecked` | skips checking, runs on the AST interpreter (legacy scripts) |

```go
errs, err := lug.CheckString(src, "plugin.lua")
if err != nil {
	return err // a syntax error, not a type error
}
for _, e := range errs {
	fmt.Printf("plugin.lua:%d: %s\n", e.Line, e.Msg)
}
```

The other `internal/types` entry point, `Analyze(file) *Info`, returns
`Info{Errors, ExprTypes, Annotations, Locals}` for the compiler to specialize
operations and emit runtime guards.

---

## 5. Static types → runtime (kind guards)

Checking happens at compile time, but part of it lands in the VM:

- `kindMask` in `internal/compile/guards.go` maps a static `Type.Kind` to a
  bitmask of value kinds (unions take the union of masks); `any`, `unknown`,
  function, table and friends return 0, meaning no guard is emitted.
- Guards compile to `ir.OpGuard`, and the VM checks the actual value's kind
  when it reaches a **typed local store, a known record field access, or an
  annotated Lua function's arguments and returns**.
- Record field shapes, function signatures, singleton values and generic
  constraints are **static only** — not re-checked at runtime.
- A guard failure is an ordinary Lua error that `pcall` can catch; calls made
  from Go are checked the same way.

---

## 6. The Go ↔ Lua boundary

### Go → Lua (`Pack` / `WrapValue` in `runtime/reflect.go`)

| Go value | Lua value |
| --- | --- |
| `nil` | `nil` |
| `float32/64`, all `int/uint` widths | `number` (converted to `float64`) |
| `string` / `bool` | `string` / `boolean` |
| `*Table` | `table` |
| `Fn` / `*Closure` / any Go function | `function` (functions are wrapped as closures; common scalar signatures use direct adapters, the rest use reflection) |
| everything else | `userdata` (the same object; changes made in Lua are visible in Go) |

### Lua → Go (argument conversion, `toGo` in `reflect.go`)

| Go parameter type | Accepted Lua values |
| --- | --- |
| `float32/64` | `number` |
| all `int/uint` widths | `number`, and it must be integral |
| `string` | `string` or `number` |
| `bool` | `boolean` |
| `any` | userdata unwraps to the original Go value; table gives `*Table`; anything else gives `Value` |
| slice / array | the table's dense array part (arrays require an exact length) |
| map | all of the table's key/value pairs |
| pointer / struct | the userdata's `Data` |

A failed conversion raises a Lua error. **A Go function's final `error`
return becomes a Lua error** catchable with `pcall`. Userdata exposes exported
fields and methods: both `obj:m(a)` and `obj.m(a)` work, and `#v` goes through
`userdataLen`.

### Reading results on the host (`generic.go`)

- `As[T]` / `Get[T]` / `GetOK[T]`: `T` ∈ `Value`, `float64`, `int64`, `int`,
  `string`, `bool`, `*Table`; `Get` panics on a shape mismatch (a host
  programming error), `GetOK` is the tolerant form.
- `Run1[T]`: runs a one-value chunk and converts.
- `Slice[T]` / `TableOf[T]`: table array part ↔ Go slice.
- `Userdata[T]`: unwraps a value exposed with `Expose` (both `*T` and `T` work).
- `Bind` and `Expose` deliberately stay `any`-typed: a Lua binding may take
  any signature, and Go type sets cannot express "any function signature".

```go
lug.Bind(env, "half", func(n float64) (float64, error) { return n / 2, nil })
lug.Expose(env, "player", &Player{HP: 100})
hp, err := lug.Run1[float64](env, chunk)
```

---

## 7. Metamethods and typing

- The metamethod list: `__add/sub/mul/div/mod/pow/idiv`,
  `__band/bor/bxor/shl/shr/bnot/unm`, `__lt/le/eq`, `__index/__newindex`
  (including userdata), `__len`, `__concat`, `__call`, `__pairs`,
  `__tostring`, `__metatable`.
- `type()` is not affected by metatables; `tostring`/`print` are affected by
  `__tostring`.
- Because metatables can make any operation on tables legal, the checker
  marks `setmetatable`'s return as `any` and does not judge table operations
  statically.

---

## 8. Boundaries and limitations

- Checking sees one file at a time: a `require`d module is `any`, with no
  cross-file analysis and no recursive validation of imported tables.
- No flow-based narrowing.
- Numbers are `float64` only; `string.pack`/`string.unpack` accept integer
  widths of at most 8 bytes (wider values cannot round-trip through a
  `float64`).
- Host globals are resolved at execution time; to check calls to a host
  function, introduce a local signature first:
  `local add: (number, number) -> number = hostAdd`.
