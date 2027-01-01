package vm

import (
	"testing"

	"github.com/pulseaiclub/lug/internal/compile"
	"github.com/pulseaiclub/lug/internal/parser"
	lg "github.com/pulseaiclub/lug/runtime"
)

func runTyped(t *testing.T, source string) []lg.Value {
	t.Helper()
	file, err := parser.Parse([]byte(source), "=typed-vm-test")
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := compile.Compile(file, "=typed-vm-test")
	if err != nil {
		t.Fatal(err)
	}
	var out []lg.Value
	if err := lg.Protect(func() { out = Chunk(chunk)(lg.NewCore(), nil) }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClosuresAndMultipleValues(t *testing.T) {
	got := runTyped(t, `
		local function fact(n)
			if n <= 1 then return 1 end
			return n * fact(n - 1)
		end
		local n = 0
		local function inc() n = n + 1; return n end
		local function many(...) return ... end
		local a, b, c = many(1, 2, 3)
		return fact(5), inc(), inc(), a, b, c
	`)
	want := []float64{120, 1, 2, 1, 2, 3}
	if len(got) != len(want) {
		t.Fatalf("got %d results, want %d: %v", len(got), len(want), got)
	}
	for i, n := range want {
		if !got[i].IsNumber() || got[i].Num() != n {
			t.Fatalf("result %d = %v, want %v", i, got[i], n)
		}
	}
}

func TestFunctionLiteralAndMethod(t *testing.T) {
	got := runTyped(t, `
		local add = function(a, b) return a + b end
		local object = {value = 4}
		function object:add(n) return self.value + n end
		return add(2, 3), object:add(6)
	`)
	if len(got) != 2 || got[0].Num() != 5 || got[1].Num() != 10 {
		t.Fatalf("results = %v, want 5, 10", got)
	}
}

func TestFixedCallResults(t *testing.T) {
	got := runTyped(t, `
		local function pair(a, ...) return a, ... end
		local function first(a) return (pair(a, 9)) end
		local function empty(x) end
		local a, b = pair(1, 2)
		local t = {pair(3, 4)}
		return a, b, t[1], t[2], first(5), empty(6), pair(7, 8)
	`)
	if len(got) != 8 || !got[5].IsNil() {
		t.Fatalf("result shape: %v", got)
	}
	for i, v := range got {
		if i != 5 && v != lg.Int(int64(i+1)) {
			t.Errorf("result %d = %v", i, v)
		}
	}
}

func TestLocalCallAllocations(t *testing.T) {
	file, err := parser.Parse([]byte(`
		local function add(a: number, b: number): number return a + b end
		local total = 0
		for i = 1, 1000 do total = add(total, i) end
		return total`), "=local-call")
	if err != nil {
		t.Fatal(err)
	}
	c, err := compile.Compile(file, "=local-call")
	if err != nil {
		t.Fatal(err)
	}
	fn, env := Chunk(c), lg.NewCore()
	defer func() { _ = env.Close() }()
	allocs := testing.AllocsPerRun(10, func() {
		out := fn(env, nil)
		if len(out) != 1 || out[0].Num() != 500500 {
			t.Fatalf("unexpected total: %v", out)
		}
	})
	// Allow for chunk setup, the closure and the host result, but no
	// argument or return allocations proportional to the iteration count.
	if allocs > 20 {
		t.Errorf("1000 local calls allocated %.0f times", allocs)
	}
}

func TestClosureUsesDefinitionEnvForNilInvocation(t *testing.T) {
	file, err := parser.Parse([]byte(`
		return function() return string.upper(prefix .. "value") end
	`), "=closure-env")
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := compile.Compile(file, "=closure-env")
	if err != nil {
		t.Fatal(err)
	}
	env := lg.New()
	defer func() { _ = env.Close() }()
	env.Set("prefix", lg.String("defined-"))
	vals := Chunk(chunk)(env, nil)
	if len(vals) != 1 {
		t.Fatalf("chunk returned %d values, want closure", len(vals))
	}
	got := lg.Call(nil, vals[0], nil)
	if len(got) != 1 || !got[0].IsString() || got[0].Str() != "DEFINED-VALUE" {
		t.Fatalf("nil-env closure call = %v, want DEFINED-VALUE", got)
	}
}
