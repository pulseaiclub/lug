package types

// Behavioral tests for the checker — annotations, aliases, generics and
// operators, including inference and explicit dynamic escape hatches.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug/internal/parser"
)

func checkSrc(t *testing.T, src string) []Error {
	t.Helper()
	f, err := parser.Parse([]byte(src), "test.lua")
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	return Check(f, "test.lua")
}

func TestChecksClean(t *testing.T) {
	cases := []string{
		// unannotated code stays gradual
		`local x = 5`,
		`local x: any = 5; x = "now a string"; print(x)`,
		`return "a" < "b"`,
		`local function id<T>(arg: T): T local x: T = arg; return x end`,
		`type Node = {next: Node?}; local function id(n: Node): Node return n end`,
		`local function f(b: boolean): number if b then return 1 else return 2 end end`,
		`http.serve({port=0}); os.execute()`,
		`someUnknownGlobal(someOtherUnknown(1), {})`,
		`local t = {}; t.x = 1; print(t.x, t.anything)`,
		`local t = {}; setmetatable(t, {__add = function() return 1 end}); local s = t + 1`,
		// annotations that hold
		`local a: number = 42`,
		`local a: number, b: string = 1, "two"`,
		`local x: number? = nil`,
		`local m: "read" | "write" = "read"`,
		`local b: true | false = true`,
		`local s: string = "hello"`,
		// functions
		`function add(a: number, b: number): number return a + b end; print(add(1, 2))`,
		`local f: (number, string) -> number`,
		`local f: (number, number) -> string = function(a: number, b: number) return tostring(a + b) end`,
		`local f: () -> number = function() return 1 end`,
		`local f: (number) -> number = function(n) return n end`,
		`local xs: {number} = {1, 2, 3}`,
		`local m: {[string]: number} = {a = 1, b = 2}`,
		// optional params make missing calls legal
		`local function greet(name: string?, greeting: string?) end; greet(); greet("x")`,
		// varargs
		`function sum(...: number) end; sum(1, 2, 3)`,
		`local total: (...number) -> number = function(...) return 0 end; total(1, 2)`,
		// libraries
		`print(type("x"), tostring(1), tonumber("42"))`,
		`local n = string.len("hello") + math.floor(1.5)`,
		`local ok, err = pcall(error, "boom")`,
		`local x = assert(5); local s: string = tostring(x)`,
		`json.encode({a = 1}); local d = json.decode("{}")`,
		`local digest = crypto.hmac_sha256("k", "m"); hex.encode(digest)`,
		`http.request{url = "https://x", timeout = 1}`,
		`select("#", 1, 2)`,
		// methods on annotated tables
		`local M: {f: (number) -> number} = {f = function(x) return x end}; print(M.f(2))`,
		// generic instantiation
		`local function id<T>(x: T): T return x end; local s: string = id("hi"); local n: number = id(37)`,
		// recursive aliases resolve lazily; an empty constructor seeds a
		// structure that grows later
		`type Tree = { value: number, children: {Tree} }
local t: Tree = { value = 1, children = { { value = 2, children = {} } } }`,
		`type Tree = { value: number, children: {Tree} }
local t: Tree = { value = 1, children = { { value = 2, children = {} }, {} } }`,
		// mutually recursive aliases
		`type A = {b: B}
type B = {a: A}
local x: A = {b = {a = {b = {}}}}`,
		// self-referential function value
		`local function fib(n: number): number if n < 2 then return n end return fib(n - 1) + fib(n - 2) end`,
		// typeof
		`local t = {a = 1}; local u: typeof(t) = {a = 2}`,
		// for loops
		`for i: number = 1, 10 do print(i) end`,
		`for k: string, v: number in pairs({}) do print(k, v) end`,
		// nil is guarded only where it can really flow
		`local x: number? = nil; if x then print(x) end`,
		// declared but not yet assigned: reads see the type with nil
		`local f: () -> number; print(f)`,
		`local n: number; n = 5; print(n + 1)`,
		// an optional callee stays gradual: `if f then f()` is idiomatic
		`local f: (() -> number)? = nil
if f then print(f()) end`,
		// aliased generics bind structurally, including through refs
		`type Box<T> = {v: T}
local function id<T>(v: Box<T>): T return v.v end
print(id({v = "ok"}))`,
		// aliased names may shadow across scopes
		`do
			type T = {a: number}
			local x: T = {a = 1}
		end
		type T = {b: string}
		local y: T = {b = "s"}`,
		// repeat bodies declare aliases like any block
		`repeat type Num = number local x: Num = 1 until true`,
		// table unions pick a fitting part
		`type A = {a: number}; type B = {b: string}; local x: A | B = {b = "s"}`,
		// discriminated unions: guarded access stays silent
		`type Shape = {circle: {r: number}} | {rect: {w: number, h: number}}
local s: Shape = {circle = {r = 1}}
if s.circle then print(s.circle.r) end`,
	}
	for _, src := range cases {
		errs := checkSrc(t, src)
		if len(errs) != 0 {
			t.Errorf("expected no errors for %q, got %v", src, errs)
		}
	}
}

func TestReportsErrors(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		// canonical annotation mismatches
		{`local x = 5; x = "now a string"`, "not assignable"},
		{`local x = true; local function change() x = 42 end`, "not assignable"},
		{`pcall(function() local x: number = false end)`, "not assignable"},
		{`return "10" + 2`, "arithmetic"},
		{`local a: number = "Hello Types!"`, "'string' is not assignable to 'number'"},
		{`local a: number, b: string = "one", 2`, "'string' is not assignable to 'number'"},
		{`local b: string, a: number = 1, "x"`, "'number' is not assignable to 'string'"},
		{`local x: number = 1
x = "two"`, "'string' is not assignable to 'number'"},
		// calls
		{`function f(x: number): number return x end; f = 1`, "not assignable"},
		{`function f(x: number): number return x end; f = host; f("wrong")`, "not assignable"},
		{`function double(x: number) return x * 2 end
double("two")`, "not assignable"},
		{`function f(x: number) end
f()`, "argument 'x' is missing"},
		{`local x: number = 1
x()`, "attempt to call a value of type 'number'"},
		// returns
		{`function foo(): (number, string) return 1, 2 end`, "not assignable"},
		{`function f(): number return "s" end`, "not assignable"},
		{`function f(): number end`, "missing return value"},
		{`function f(b: boolean): number if b then return 1 end end`, "missing return value"},
		// tables
		{`type T<a> = {v: a}
local bad: T<number> = {v = "foo"}`, "'string' is not assignable to 'number'"},
		{`local t: {x: number} = {}`, `Field "x" is missing`},
		{`local t: {x: number} = {x = 1, y = 2}`, `Field "y" is not part of`},
		{`local xs: {number} = {1, 2, "x"}`, "not assignable"},
		{`local m: {[string]: number} = {a = "x"}`, "not assignable"},
		// sealed tables reject unknown fields
		{`local t: {x: number} = {x = 1}
print(t.y)`, `Field "y" is missing`},
		{`type A = {a: number}
type B = {b: string}
local x: A | B = {c = 1}`, "not assignable"},
		// singletons
		{`local t: "hello" = "world"`, `'"world"' is not assignable to '"hello"'`},
		{`local t: true = false`, "not assignable"},
		{`local b: boolean = 1`, "not assignable"},
		// unions and optionals
		{`local x: number | string = {}`, "not assignable"},
		{`local x: number? = nil
local y: number = x`, "'number | nil' is not assignable"},
		{`local x: number? = nil
print(x + 1)`, "attempt to perform arithmetic on type 'number | nil'"},
		// nil and unknown field access
		{`local x = nil
print(x.y)`, "attempt to index a value of type 'nil'"},
		// operators
		{`local x: boolean = true
print(x + 1)`, "attempt to perform arithmetic on type 'boolean'"},
		{`print(1 < "2")`, "attempt to compare number with string"},
		{`local f = nil
print(f() .. "s")`, "attempt to call a value of type 'nil'"},
		{`print(#5)`, "attempt to get length"},
		// aliases
		{`type T = number
local x: T = "s"`, "not assignable"},
		{`local x: DoesNotExist = 1`, "unknown type 'DoesNotExist'"},
		{`type A<T> = {x: A<{T}>}`, "expands without bound"},
		{`type A<T = A> = {x: T}`, "cyclic"},
		{`type A = A | number`, "cyclic"},
		{`type A = B; type B = A?`, "cyclic"},
		// structural generics bind from arguments
		{`local function f<T>(x: {v: T}): T return x.v end
local s: string = f({v = 1})`, "'number' is not assignable to 'string'"},
		// calling a union with no callable part is a definite error
		{`local x: number | string = 1
x()`, "attempt to call a value of type"},
		{`local k = "k"
local t: {[string]: number} = {[k] = "oops"}`, "'string' is not assignable to 'number'"},
		{`type T = number
type T = string`, "already defined"},
		{`type P<T> = {x: T}
local p: P = {x = 1}`, "expects a type argument"},
		{`type P<T> = {x: T}
local p: P<number, string> = {x = 1}`, "too many type arguments"},
		// generics: conflict downgrades to any, but arity errors stay
		{`local function id<T>(x: T): T return x end
local s: string = id()`, "argument 'x' is missing"},
		// libraries
		{`string.format(5)`, "not assignable"},
		{`math.floor("x")`, "not assignable"},
		{`math.nothing()`, `Field "nothing" is missing`},
		// for loops
		{`for i: number = "a", 10 do end`, "bound must be a number"},
		{`for i = "10", 20 do end`, "bound must be a number"},
		{`for i: string = 1, 10 do end`, "control variable must be a number, got 'string'"},
		{`local n: number
print(n + 1)`, "attempt to perform arithmetic on type 'number | nil'"},
		{`local n: number
n = 5
print(n + 1)`, ""},
	}
	for _, tc := range cases {
		errs := checkSrc(t, tc.src)
		if tc.want == "" {
			if len(errs) != 0 {
				t.Errorf("expected no errors for %q, got %v", tc.src, errs)
			}
			continue
		}
		if len(errs) == 0 {
			t.Errorf("expected an error for %q, got none", tc.src)
			continue
		}
		found := false
		for _, e := range errs {
			if contains(e.Msg, tc.want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected error containing %q for %q, got %v", tc.want, tc.src, errs)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestOSBuiltinRuntimeShapes(t *testing.T) {
	for _, src := range []string{
		`os.exit(true)`,
		`local d: {year: number} = os.date("*t")`,
	} {
		if errs := checkSrc(t, src); len(errs) != 0 {
			t.Errorf("expected no errors for %q, got %v", src, errs)
		}
	}
}

func TestMultiValueCalls(t *testing.T) {
	f, err := parser.Parse([]byte(`local function pair(): (number, string) return 1, "ok" end
local n: number, s: string = pair()`), "test.lua")
	if err != nil {
		t.Fatal(err)
	}
	info := Analyze(f, "test.lua")
	if len(info.Errors) != 0 || len(info.ExprTypes) == 0 {
		t.Fatalf("Analyze lost multi-value information: errors=%v exprs=%d", info.Errors, len(info.ExprTypes))
	}

	clean := []string{
		`local function pair(): (number, string) return 1, "ok" end
		local n: number, s: string = pair()`,
		`local function pair(): (number, string) return 1, "ok" end
		local function use(n: number, s: string): string return s end
		local s: string = use(pair())`,
		`local function pair(): (number, string) return 1, "ok" end
		local function wrap(): (number, string) return pair() end`,
		`local n: number, s: string = unknownCall()`,
		`local function f(...: number): (number, number) return ... end`,
	}
	for _, src := range clean {
		if errs := checkSrc(t, src); len(errs) != 0 {
			t.Errorf("expected no errors for %q, got %v", src, errs)
		}
	}
	bad := []struct {
		src  string
		want string
	}{
		{`local function pair(): (number, string) return 1, "ok" end
		local a: string, b: number = pair()`, "not assignable"},
		{`local function pair(): (number, string) return 1, "ok" end
		local function wrap(): (number, number) return pair() end`, "return value"},
		{`local function f(...: number): (number, string) return ... end`, "not assignable"},
	}
	for _, tc := range bad {
		errs := checkSrc(t, tc.src)
		found := false
		for _, err := range errs {
			if contains(err.Msg, tc.want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected %q for %q, got %v", tc.want, tc.src, errs)
		}
	}
}

// TestGoldenScriptsCheckClean guards the gradual contract against the
// interpreter's own corpus: none of the working test scripts may produce
// type errors, whatever dynamic idioms they use.
func TestGoldenScriptsCheckClean(t *testing.T) {
	entries, err := filepath.Glob(filepath.Join("..", "interp", "testdata", "*.lua"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no golden scripts found")
	}
	for _, path := range entries {
		// scripts with an expected runtime error are negative tests: the
		// interpreter is supposed to fail on them, so their types are
		// broken on purpose
		if _, err := os.Stat(strings.TrimSuffix(path, ".lua") + ".wanterr"); err == nil {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.Parse(data, filepath.Base(path))
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		if errs := Check(f, filepath.Base(path)); len(errs) > 0 {
			t.Errorf("%s: unexpected type errors: %v", path, errs)
		}
	}
}
