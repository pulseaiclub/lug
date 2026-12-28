package interp_test

import (
	"strings"
	"testing"

	"github.com/pulseaiclub/lug/internal/interp"
	lg "github.com/pulseaiclub/lug/runtime"
)

func TestLocalBindings(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []float64
	}{
		{"extra values", `local x = 1, 2; return x`, []float64{1}},
		{"shadowing", `local x=1; local f=function()return x end; local x=2; return f()`, []float64{1}},
		{"shared outer binding", `
			local x, get, inc = 1
			do
				get = function() return x end
				inc = function() x = x + 1 end
			end
			x = 5
			local x = 2
			inc()
			return get(), x`, []float64{6, 2}},
		{"recursive local", `
			local function f(n) if n == 0 then return 1 end return n*f(n-1) end
			local saved = f
			local f = 0
			return saved(4)`, []float64{24}},
		{"goto reopens only exited locals", `
			local fs, n = {}, 0
			goto again
			::again::
			n = n + 1
			local x = n
			fs[n] = function() return x*10 + n end
			if n < 3 then goto again end
			return fs[1](), fs[2](), fs[3]()`, []float64{13, 23, 33}},
		{"goto across two labels", `
			local fs, n = {}, 0
			::outer::
			local x = n
			::inner::
			local y = n
			n = n + 1
			fs[n] = function() return 10*x + y end
			if n == 1 then goto inner end
			if n == 2 then goto outer end
			return fs[1](), fs[2](), fs[3]()`, []float64{0, 1, 22}},
		{"RHS order and adjustment", `
			local n = 0
			local function mark(i) n = 10*n + i; return i, i+1 end
			local x = mark(1), mark(2), mark(3)
			local a,b,c = mark(4), mark(5)
			return x, a, b, c, n`, []float64{1, 4, 5, 6, 12345}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := interp.Parse(tc.src, "=bindings")
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.Run(lg.New())
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i, want := range tc.want {
				if !lg.EQ(nil, got[i], lg.Number(want)) {
					t.Fatalf("result %d: got %v, want %v", i, got[i], want)
				}
			}
		})
	}
}

func TestBadNumericForEvaluatedOnce(t *testing.T) {
	for _, tc := range []struct{ part, bounds string }{
		{"initial value", "bad(), 2"},
		{"limit", "1, bad()"},
		{"step", "1, 2, bad()"},
	} {
		t.Run(tc.part, func(t *testing.T) {
			p, err := interp.Parse(`
				calls = 0
				local function bad() calls = calls + 1; return false end
				for i = `+tc.bounds+` do end`, "=for")
			if err != nil {
				t.Fatal(err)
			}
			env := lg.New()
			_, err = p.Run(env)
			if err == nil || !strings.Contains(err.Error(), "bad 'for' "+tc.part+" (number expected, got boolean)") {
				t.Fatalf("unexpected error: %v", err)
			}
			if calls := env.Get("calls"); !lg.EQ(env, calls, lg.Number(1)) {
				t.Fatalf("bad() called %v times, want 1", calls)
			}
		})
	}
}
