package lug_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug"
)

func TestCompileDefaultRunsIRVM(t *testing.T) {
	s, err := lug.Compile(`
		local n: number = 1 + 2
		return math.floor(n + 0.5)
	`, "=default")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n, ok := lug.As[float64](rets[0]); !ok || n != 3 {
		t.Fatalf("result = %v, want 3", rets)
	}
	if errs := s.TypeCheck(); len(errs) != 0 {
		t.Fatalf("default script reported errors after compilation: %v", errs)
	}
}

func TestCompileTypedRunsIRVM(t *testing.T) {
	s, err := lug.CompileTyped(`
		local n: number = 1 + 2
		return math.floor(n + 0.5)
	`, "=typed")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n, ok := lug.As[float64](rets[0]); !ok || n != 3 {
		t.Fatalf("result = %v, want 3", rets)
	}
	if errs := s.TypeCheck(); len(errs) != 0 {
		t.Fatalf("typed script reported errors after compilation: %v", errs)
	}
}

func TestCompileTypedRunsWithoutEnvironment(t *testing.T) {
	s, err := lug.CompileTyped(`return 1 + 2`, "=no-env")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n, ok := lug.As[float64](rets[0]); !ok || n != 3 {
		t.Fatalf("result = %v, want 3", rets)
	}
}

func TestCompileTypedSupportsShadowedLocals(t *testing.T) {
	s, err := lug.CompileTyped(`
		local value: number = 1
		local value: number = 2
		return value
	`, "=shadow")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n, ok := lug.As[float64](rets[0]); !ok || n != 2 {
		t.Fatalf("result = %v, want 2", rets)
	}
}

func TestCompileTypedLexicalScopes(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"do", `local x = 1; do local x = 2 end; return x`},
		{"branches", `
			local x, y = 1, 0
			if false then local x = 2
			elseif x == 1 then local x = x + 3; y = x
			else local x = 5; y = x end
			return x, y`},
		{"while", `
			local x, n = 1, 0
			while n < 2 do local x = x + 1; n = n + 1 end
			return x, n`},
		{"repeat condition", `
			local x, n = 9, 0
			repeat n = n + 1; local x = n until x >= 2
			return x, n`},
		{"numeric for", `
			local i, f = 4, {}
			for i = i - 3, i - 2 do f[i] = function() return i end end
			return i, f[1](), f[2]()`},
		{"loop only variable", `for i = 1, 2 do end; return i`},
		{"generic for", `
			local v, sum = 7, 0
			for k, v in ipairs({3, 4}) do sum = sum + k * v end
			return k, v, sum`},
		{"escaping closures", `
			local x, f = 1, {}
			local function outer() return x end
			do
				local x = x + 1
				f.get = function() return function() return x end end
				x = x + 1
			end
			x = x + 10
			return outer(), f.get()(), x`},
		{"recursive local in loop", `
			local f = {}
			for i = 1, 2 do
				local function step(n)
					if n == 0 then return i end
					return step(n - 1)
				end
				f[i] = step
			end
			return f[1](1), f[2](1)`},
		{"local function redeclaration", `
			local function f() return 1 end
			local function first() return f() end
			local function f() return 2 end
			return first(), f()`},
		{"same block redeclaration", `
			local function test(x)
				local function inc() x = x + 1; return x end
				local x = x + 10
				return inc(), x
			end
			return test(2)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oracle, err := lug.CompileUnchecked(tc.src, "=oracle")
			if err != nil {
				t.Fatalf("AST oracle compile: %v", err)
			}
			want, err := oracle.Run(lug.New())
			if err != nil {
				t.Fatalf("AST oracle run: %v", err)
			}
			s, err := lug.CompileTyped(tc.src, "=scope")
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Run(lug.New())
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("VM: %v, err = %v; AST: %v", got, err, want)
			}
		})
	}
}

func TestCompileDefaultRejectsTypeErrors(t *testing.T) {
	_, err := lug.Compile(`local n: number = "not a number"`, "=bad-type-default")
	var typedErr *lug.TypedCompileError
	if !errors.As(err, &typedErr) {
		t.Fatalf("error = %v, want TypedCompileError", err)
	}
	if len(typedErr.Errors) != 1 {
		t.Fatalf("errors = %v, want one diagnostic", typedErr.Errors)
	}
}

func TestCompileTypedRejectsTypeErrors(t *testing.T) {
	_, err := lug.CompileTyped(`local n: number = "not a number"`, "=bad-type")
	var typedErr *lug.TypedCompileError
	if !errors.As(err, &typedErr) {
		t.Fatalf("error = %v, want TypedCompileError", err)
	}
	if len(typedErr.Errors) != 1 {
		t.Fatalf("got %d type errors, want 1", len(typedErr.Errors))
	}
}

func TestCompileTypedSupportsControlFlow(t *testing.T) {
	s, err := lug.CompileTyped(`
		local n: number = 0
		while n < 5 do
			n = n + 1
			if n == 3 then break end
		end
		if n == 3 then
			return {"ok", answer = n, ["extra"] = true}
		else
			return {"bad"}
		end
	`, "=control-flow")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	tab := rets[0].Table()
	if tab == nil || tab.Get(lug.Number(1)).Str() != "ok" || tab.Get(lug.String("answer")).Num() != 3 || !tab.Get(lug.String("extra")).BoolVal() {
		t.Fatalf("result = %v, want table with control-flow values", rets)
	}
}

func TestCompileTypedSupportsTableReadWrite(t *testing.T) {
	s, err := lug.CompileTyped(`
		local t = {1, 2, name = "before"}
		t[2] = t[1] + 4
		t.name = "after"
		return t
	`, "=table-write")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	tab := rets[0].Table()
	if tab == nil || tab.Get(lug.Number(2)).Num() != 5 || tab.Get(lug.String("name")).Str() != "after" {
		t.Fatalf("result = %v, want updated table", rets)
	}
}

func TestCompileTypedSupportsShortCircuitLowering(t *testing.T) {
	s, err := lug.CompileTyped(`return false and error("must not run")`, "=short-circuit")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil || len(rets) != 1 || rets[0].BoolVal() {
		t.Fatalf("short-circuit result = %v, err = %v", rets, err)
	}
}

func TestCompileTypedReturnsValuesAndMutatesGlobals(t *testing.T) {
	env := lug.New()
	defer func() { _ = env.Close() }()
	env.Set("counter", lug.Number(4))
	s, err := lug.CompileTyped(`
		counter = counter + 1
		return counter, "done"
	`, "=typed-global")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	for _, want := range []float64{5, 6} {
		rets, err := s.Run(env)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(rets) != 2 || rets[0].Num() != want || rets[1].Str() != "done" {
			t.Fatalf("results = %v, want %v, done", rets, want)
		}
	}
	if got := env.Get("counter").Num(); got != 6 {
		t.Fatalf("global counter = %v, want 6", got)
	}
}

func TestCompileTypedNestedTraceback(t *testing.T) {
	s, err := lug.CompileTyped(`
		local function inner()
			return debug.traceback("nested")
		end
		local function outer()
			return inner()
		end
		return outer()
	`, "=typed-traceback")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	trace := rets[0].Str()
	for _, want := range []string{
		"nested\nstack traceback:",
		"typed-traceback:6: in function 'inner'",
		"typed-traceback:8: in function 'outer'",
		"typed-traceback: in main chunk",
	} {
		if !strings.Contains(trace, want) {
			t.Fatalf("traceback missing %q:\n%s", want, trace)
		}
	}
}

func TestCompileTypedCoroutineYieldResumeAndError(t *testing.T) {
	s, err := lug.CompileTyped(`
		local function body()
			coroutine.yield("pause")
			error("boom")
		end
		local co = coroutine.create(body)
		local ok1, value = coroutine.resume(co)
		local ok2, failure = coroutine.resume(co)
		return ok1, value, ok2, failure
	`, "=typed-coroutine")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rets) != 4 || !rets[0].BoolVal() || rets[1].Str() != "pause" || rets[2].BoolVal() || rets[3].Str() != "boom" {
		t.Fatalf("results = %v, want true, pause, false, boom", rets)
	}
}

func TestCompileTypedLoadRunsLoadedChunk(t *testing.T) {
	s, err := lug.CompileTyped(`
		local chunk, loadErr = load("return 40 + 2", "=loaded")
		if chunk == nil then error(loadErr) end
		return chunk()
	`, "=typed-load")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(lug.New())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rets) != 1 || rets[0].Num() != 42 {
		t.Fatalf("results = %v, want 42", rets)
	}
}

func TestCompileTypedNilEnvironmentSupportsLocalClosure(t *testing.T) {
	s, err := lug.CompileTyped(`
		local value = 41
		local function addOne() return value + 1 end
		return addOne()
	`, "=typed-nil-env")
	if err != nil {
		t.Fatalf("CompileTyped: %v", err)
	}
	rets, err := s.Run(nil)
	if err != nil {
		t.Fatalf("Run(nil): %v", err)
	}
	if len(rets) != 1 || rets[0].Num() != 42 {
		t.Fatalf("results = %v, want 42", rets)
	}
}
