package lug_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/pulseaiclub/lug"
)

func TestDynamicTypeGuards(t *testing.T) {
	env := lug.New()
	defer func() { _ = env.Close() }()
	lug.Bind(env, "bad", func() string { return "42" })
	for _, src := range []string{
		`type Size = number; local n: Size = bad()`,
		`local n: number = ...`,
		`local n = 0; n = bad()`,
		`function f(x: number): number return x end; f = bad()`,
		`local function f(x: number): number return x end; f = bad()`,
		`local p: {x: number} = {x = 1}; p.x = bad()`,
		`local p: {x: number} | {x: boolean} = {x = 1}; p.x = bad()`,
		`local p: {x: number} = {x = 1}; rawset(p, "x", bad()); return p.x`,
		`local function pair() return 1, 2 end; local a, b = pair(); b = bad()`,
		`local n: number = 0; local function update() n = bad() end; update()`,
		`local function value(): number return bad() end; value()`,
		`local function value(): (number, number) return 1, bad() end; value()`,
		`local function value(x): (number, number) return x, bad() end; local n = value(1)`,
		`local function value(x: number) return x end; local n = value((bad()))`,
	} {
		s, err := lug.Compile(src, "=guard")
		if err != nil {
			t.Fatalf("compile %s: %v", src, err)
		}
		if _, err := s.Run(env); err == nil || !strings.Contains(err.Error(), "type error") {
			t.Errorf("%s: expected runtime type error, got %v", src, err)
		}
	}
	out, err := lug.DoString(env, `
		local function f(x: number, ...: number): number return x end
		local ok, msg = pcall(f, 1, "oops")
		return ok, msg, f`)
	if err != nil || len(out) != 3 || out[0] != lug.False || !strings.Contains(out[1].Str(), "argument 2") {
		t.Fatalf("pcall guard: %v, %v", out, err)
	}
	if _, err := lug.CallErr(env, out[2], lug.String("2")); err == nil || !strings.Contains(err.Error(), "expected number") {
		t.Errorf("host call: %v", err)
	}
}

func TestHostCanReplaceGlobal(t *testing.T) {
	env := lug.NewCore()
	defer func() { _ = env.Close() }()
	lug.Bind(env, "mutate", func() { env.Set("g", lug.String("host")) })
	out, err := lug.DoString(env, `g = 1; mutate(); local current = g; return current`)
	if err != nil || len(out) != 1 || out[0].Str() != "host" {
		t.Fatalf("global read: %v, %v", out, err)
	}
}

func TestHostCanWrapClosure(t *testing.T) {
	env := lug.NewCore()
	defer func() { _ = env.Close() }()
	out, err := lug.DoString(env, `return function(x) return x + 1 end`)
	if err != nil {
		t.Fatal(err)
	}
	lug.Bind(env, "bound", func(a lug.Value) lug.Value { return a })
	caller, err := lug.Compile(`local x = f(1); return x, f(2)`, "=wrap")
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range []lug.Value{out[0], env.Get("bound")} {
		env.Set("f", f)
		got, err := caller.Run(env)
		if err != nil || !slices.Equal(got, []lug.Value{lug.Int(int64(2 - i)), lug.Int(int64(3 - i))}) {
			t.Fatalf("original call: %v, %v", got, err)
		}
		for _, results := range [][]lug.Value{nil, {lug.Number(99)}, {lug.Number(99), lug.True}} {
			f.Closure().Fn = func(*lug.Env, []lug.Value) []lug.Value { return results }
			first := lug.Nil
			if len(results) > 0 {
				first = results[0]
			}
			got, err = caller.Run(env)
			if err != nil || !slices.Equal(got, append([]lug.Value{first}, results...)) {
				t.Fatalf("host replacement returning %v: %v, %v", results, got, err)
			}
		}
	}
}

func TestFixedCallPacksAndRebinding(t *testing.T) {
	env := lug.New()
	defer func() { _ = env.Close() }()
	s, err := lug.Compile(`
		local a, b = apply(2)
		local t = {apply(3)}
		return a, b, t[1], t[2], (apply(4)), apply(5)`, "=fixed")
	if err != nil {
		t.Fatal(err)
	}
	n := lug.Number
	for _, tc := range []struct {
		fn   any
		want []lug.Value
	}{
		{func(x int) int { return x + 1 }, []lug.Value{n(3), lug.Nil, n(4), lug.Nil, n(5), n(6)}},
		{func(x int) (int, int) { return x, x * 2 }, []lug.Value{n(2), n(4), n(3), n(6), n(4), n(5), n(10)}},
	} {
		lug.Bind(env, "apply", tc.fn)
		got, err := s.Run(env)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%T: got %v, %v, want %v", tc.fn, got, err, tc.want)
		}
	}
}
