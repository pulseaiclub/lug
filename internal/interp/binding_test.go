package interp_test

import (
	"strings"
	"testing"

	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/interp"
	lg "github.com/pulseaiclub/lug/runtime"
)

func TestLocalBindings(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []float64
	}{
		{"extra values", `local x = 1, 2; return x`, []float64{1}},
		{"exit past locals to final labels", `
			local n = 1
			do
				if true then goto done end
				local x = 2
				n = x
				::done:: ::last::
			end
			return n`, []float64{1}},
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

func TestInvalidGoto(t *testing.T) {
	for _, tc := range []struct{ src, msg string }{
		{`goto L; do ::L:: end`, "no visible label"},
		{`if true then goto L else ::L:: end`, "no visible label"},
		{`local function f() goto L; do ::L:: end end`, "no visible label"},
		{`::L:: ::L::`, "already defined"},
		{`goto L; local x; ::L:: return x`, "scope of local"},
		{`do local y; goto L end; local function f() end; ::L:: return f`, "scope of local"},
		{`repeat goto L; local x; ::L:: until x`, "scope of local"},
	} {
		if _, err := interp.Parse(tc.src, "=goto"); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: got %v, want error containing %q", tc.src, err, tc.msg)
		}
	}
}

// Compile also accepts ASTs that did not pass through the parser.
func TestUnhandledGoto(t *testing.T) {
	jump := &ast.GotoStmt{Label: "missing"}
	for _, stmt := range []ast.Stmt{jump, &ast.CallStmt{Call: &ast.CallExpr{
		Fn: &ast.FuncExpr{Body: &ast.Block{Stmts: []ast.Stmt{jump}}},
	}}} {
		p := interp.Compile(&ast.File{Stmts: []ast.Stmt{stmt}}, "=goto")
		if _, err := p.Run(lg.New()); err == nil || !strings.Contains(err.Error(), "no visible label 'missing'") {
			t.Errorf("%T: unexpected error: %v", stmt, err)
		}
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
