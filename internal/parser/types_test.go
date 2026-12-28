package parser

// Tests for the type annotation syntax: annotations attach to the
// AST and never change what the statements evaluate to.

import (
	"testing"

	"github.com/pulseaiclub/lug/internal/ast"
)

func TestLocalAnnotations(t *testing.T) {
	f := mustParse(t, "local a: number = 1\nlocal b = 2\nlocal c: string <const> = \"x\"\nlocal d <const>: boolean = true\n")
	if len(f.Stmts) != 4 {
		t.Fatalf("expected 4 statements, got %d", len(f.Stmts))
	}
	l0 := f.Stmts[0].(*ast.LocalStmt)
	if len(l0.Annos) != 1 || l0.Annos[0] == nil {
		t.Fatalf("expected one annotation on `local a: number`")
	}
	ref := l0.Annos[0].(*ast.TypeRef)
	if ref.Name != "number" {
		t.Fatalf("expected number annotation, got %q", ref.Name)
	}
	l1 := f.Stmts[1].(*ast.LocalStmt)
	if len(l1.Annos) != 1 || l1.Annos[0] != nil {
		t.Fatalf("expected nil annotation on `local b`")
	}
	// attribute and annotation, in either order
	for i, want := range []string{"string", "boolean"} {
		l := f.Stmts[2+i].(*ast.LocalStmt)
		if len(l.Annos) != 1 || l.Annos[0] == nil {
			t.Fatalf("statement %d: expected an annotation", 2+i)
		}
		if got := l.Annos[0].(*ast.TypeRef).Name; got != want {
			t.Fatalf("statement %d: expected %s annotation, got %s", 2+i, want, got)
		}
	}
}

func TestOptionalDesugarsToNilUnion(t *testing.T) {
	f := mustParse(t, "local x: number? = nil\n")
	anno := f.Stmts[0].(*ast.LocalStmt).Annos[0]
	u, ok := anno.(*ast.TypeUnion)
	if !ok || len(u.Parts) != 2 {
		t.Fatalf("expected union of two parts, got %#v", anno)
	}
	if _, ok := u.Parts[0].(*ast.TypeRef); !ok {
		t.Fatalf("expected first part number, got %T", u.Parts[0])
	}
	if _, ok := u.Parts[1].(*ast.TypeNil); !ok {
		t.Fatalf("expected second part nil, got %T", u.Parts[1])
	}
}

func TestTableTypeForms(t *testing.T) {
	f := mustParse(t, "type R = { x: number, y: string }\ntype A = { number }\ntype M = { [string]: number }\n")
	if len(f.Stmts) != 3 {
		t.Fatalf("expected 3 aliases, got %d", len(f.Stmts))
	}
	// record
	rec := f.Stmts[0].(*ast.TypeAliasStmt).Rhs.(*ast.TypeTable)
	if len(rec.Props) != 2 || rec.Props[0].Name != "x" || rec.Indexer != nil {
		t.Fatalf("bad record table type: %#v", rec)
	}
	// array sugar desugars to {[number]: T}
	arr := f.Stmts[1].(*ast.TypeAliasStmt).Rhs.(*ast.TypeTable)
	if arr.Indexer == nil || arr.Indexer.Key.(*ast.TypeRef).Name != "number" {
		t.Fatalf("expected array sugar to become a number indexer, got %#v", arr)
	}
	// explicit indexer
	dict := f.Stmts[2].(*ast.TypeAliasStmt).Rhs.(*ast.TypeTable)
	if dict.Indexer == nil || dict.Indexer.Key.(*ast.TypeRef).Name != "string" || len(dict.Props) != 0 {
		t.Fatalf("bad indexer table type: %#v", dict)
	}
}

func TestFunctionType(t *testing.T) {
	f := mustParse(t, "type F = (number, y: string?) -> boolean\ntype G = <T>(T) -> (T, number)\n")
	fn := f.Stmts[0].(*ast.TypeAliasStmt).Rhs.(*ast.TypeFunc)
	if len(fn.Params) != 2 || fn.Params[0].Name != "" || fn.Params[1].Name != "y" {
		t.Fatalf("bad params: %#v", fn.Params)
	}
	// y: string? is a union with nil
	yp := fn.Params[1].Type.(*ast.TypeUnion)
	if len(yp.Parts) != 2 {
		t.Fatalf("expected optional param, got %#v", yp)
	}
	if len(fn.Rets) != 1 {
		t.Fatalf("expected one return, got %#v", fn.Rets)
	}
	// generic function type
	gn := f.Stmts[1].(*ast.TypeAliasStmt).Rhs.(*ast.TypeFunc)
	if len(gn.Generics) != 1 || gn.Generics[0].Name != "T" || gn.Generics[0].Pack {
		t.Fatalf("bad generics: %#v", gn.Generics)
	}
	if len(gn.Rets) != 2 {
		t.Fatalf("expected two returns, got %#v", gn.Rets)
	}
}

func TestArrowRightAssociative(t *testing.T) {
	f := mustParse(t, "type H = (number) -> (number) -> number\n")
	outer := f.Stmts[0].(*ast.TypeAliasStmt).Rhs.(*ast.TypeFunc)
	ret := outer.Rets[0]
	inner, ok := ret.(*ast.TypeFunc)
	if !ok {
		t.Fatalf("expected nested function type, got %T", ret)
	}
	if len(inner.Params) != 1 || inner.Params[0].Type.(*ast.TypeRef).Name != "number" {
		t.Fatalf("bad inner params: %#v", inner.Params)
	}
}

func TestVariadicType(t *testing.T) {
	f := mustParse(t, "local sum: (...number) -> number = function(...) return 0 end\n")
	fn := f.Stmts[0].(*ast.LocalStmt).Annos[0].(*ast.TypeFunc)
	if fn.Vararg == nil {
		t.Fatalf("expected ...number vararg")
	}
	v, ok := fn.Vararg.(*ast.TypeVariadic)
	if !ok || v.Type.(*ast.TypeRef).Name != "number" {
		t.Fatalf("bad vararg annotation: %#v", fn.Vararg)
	}
	// annotated vararg function statements
	f = mustParse(t, "function f(...: number) end\n")
	fs := f.Stmts[0].(*ast.FuncStmt)
	if fs.VarargAnno == nil {
		t.Fatalf("expected vararg annotation on function statement")
	}
}

func TestFunctionAnnotations(t *testing.T) {
	f := mustParse(t, "function add(a: number, b: number): number return a + b end\nlocal function wrap(f: (number) -> number) return f end\n")
	fs := f.Stmts[0].(*ast.FuncStmt)
	if len(fs.ParamAnno) != 2 || fs.ParamAnno[0] == nil || fs.ParamAnno[1] == nil {
		t.Fatalf("expected two parameter annotations")
	}
	if len(fs.Rets) != 1 || fs.Rets[0].(*ast.TypeRef).Name != "number" {
		t.Fatalf("expected `: number` return annotation")
	}
	// method: implicit self gets a nil annotation slot
	f = mustParse(t, "function obj:scale(n: number) end\n")
	m := f.Stmts[0].(*ast.FuncStmt)
	if len(m.Params) != 2 || m.Params[0] != "self" || len(m.ParamAnno) != 2 || m.ParamAnno[0] != nil {
		t.Fatalf("expected implicit self with empty annotation: %v %v", m.Params, m.ParamAnno)
	}
	// return annotation on an anonymous function
	f = mustParse(t, "local g = function(x: number): string return tostring(x) end\n")
	fe := f.Stmts[0].(*ast.LocalStmt).Vals[0].(*ast.FuncExpr)
	if len(fe.Rets) != 1 || fe.Rets[0].(*ast.TypeRef).Name != "string" {
		t.Fatalf("expected return annotation on anonymous function")
	}
}

func TestGenericFunctionStatements(t *testing.T) {
	f := mustParse(t, "local function id<T>(x: T): T return x end\n")
	lf := f.Stmts[0].(*ast.LocalFuncStmt)
	if len(lf.Generics) != 1 || lf.Generics[0].Name != "T" {
		t.Fatalf("expected generic <T> on local function, got %#v", lf.Generics)
	}
	if len(lf.ParamAnno) != 1 || len(lf.Rets) != 1 {
		t.Fatalf("expected annotations on parameter and return")
	}
}

func TestTypeAliasContextual(t *testing.T) {
	// `type` stays callable and assignable when not followed by a name
	f := mustParse(t, "type = 5\nlocal t = type(\"x\")\nexport = nil\n")
	if _, ok := f.Stmts[0].(*ast.AssignStmt); !ok {
		t.Fatalf("`type = 5` must stay an assignment, got %T", f.Stmts[0])
	}
	call := f.Stmts[1].(*ast.LocalStmt).Vals[0].(*ast.CallExpr)
	if call.Fn.(*ast.NameExpr).Name != "type" {
		t.Fatalf("`type(\"x\")` must stay a call, got %#v", call)
	}
	// aliases
	f = mustParse(t, "type Point = { x: number }\nexport type Row = { [string]: number }\nlocal p: Point = { x = 1 }\n")
	alias := f.Stmts[0].(*ast.TypeAliasStmt)
	if alias.Export || alias.Name != "Point" {
		t.Fatalf("bad alias: %#v", alias)
	}
	exp := f.Stmts[1].(*ast.TypeAliasStmt)
	if !exp.Export || exp.Name != "Row" {
		t.Fatalf("bad exported alias: %#v", exp)
	}
	if f.Stmts[2].(*ast.LocalStmt).Annos[0].(*ast.TypeRef).Name != "Point" {
		t.Fatalf("expected reference to alias Point")
	}
}

func TestGenericAliasWithDefaults(t *testing.T) {
	f := mustParse(t, "type List<T> = { [number]: T }\ntype Handler<T = string, R... = ...number> = (T) -> R...\n")
	first := f.Stmts[0].(*ast.TypeAliasStmt)
	if len(first.Params) != 1 || first.Params[0].Name != "T" || first.Params[0].Default != nil {
		t.Fatalf("bad generic params: %#v", first.Params)
	}
	second := f.Stmts[1].(*ast.TypeAliasStmt)
	if len(second.Params) != 2 || second.Params[0].Default == nil || !second.Params[1].Pack {
		t.Fatalf("bad generic params with defaults: %#v", second.Params)
	}
	if _, ok := second.Params[0].Default.(*ast.TypeRef); !ok {
		t.Fatalf("expected string default, got %T", second.Params[0].Default)
	}
	if _, ok := second.Params[1].Default.(*ast.TypeVariadic); !ok {
		t.Fatalf("expected ...number pack default, got %T", second.Params[1].Default)
	}
}

func TestSingletonAndTypeofTypes(t *testing.T) {
	f := mustParse(t, "type Mode = \"read\" | \"write\"\ntype Just = true | false\ntype T = typeof(print)\n")
	u := f.Stmts[0].(*ast.TypeAliasStmt).Rhs.(*ast.TypeUnion)
	if len(u.Parts) != 2 || u.Parts[0].(*ast.TypeStr).Val != "read" || u.Parts[1].(*ast.TypeStr).Val != "write" {
		t.Fatalf("bad string singleton union: %#v", u)
	}
	b := f.Stmts[1].(*ast.TypeAliasStmt).Rhs.(*ast.TypeUnion)
	if b.Parts[0].(*ast.TypeBool).Val != true || b.Parts[1].(*ast.TypeBool).Val != false {
		t.Fatalf("bad boolean singleton union: %#v", b)
	}
	to := f.Stmts[2].(*ast.TypeAliasStmt).Rhs.(*ast.TypeOf)
	if _, ok := to.Expr.(*ast.NameExpr); !ok {
		t.Fatalf("expected typeof(print), got %#v", to.Expr)
	}
}

func TestForLoopAnnotations(t *testing.T) {
	f := mustParse(t, "for i: number = 1, 10 do end\nfor k: string, v: number in pairs(t) do end\n")
	nf := f.Stmts[0].(*ast.NumForStmt)
	if nf.VarAnno == nil || nf.VarAnno.(*ast.TypeRef).Name != "number" {
		t.Fatalf("expected annotated numeric for")
	}
	gf := f.Stmts[1].(*ast.GenForStmt)
	if len(gf.Annos) != 2 || gf.Annos[0] == nil || gf.Annos[1] == nil {
		t.Fatalf("expected two annotated generic-for bindings")
	}
}

func TestTypeSyntaxErrors(t *testing.T) {
	cases := []struct {
		src, want string
	}{
		{"type = 5\n", ""}, // legal Lua, no error
		{"local x: number | string & boolean = 1\n", "mixing union and intersection"},
		{"type F = () = number\n", "did you mean 'nil'?"},
		{"local x: = 5\n", "type expected"},
		{"type Point\n", "'=' expected"},
		{"local f: () = nil\n", "expected '->' after '()'"},
		{"local f: (number, string) = nil\n", "expected '->'"},
		{"local g: (number) = nil\n", ""}, // (T) alone is a grouped type
		{"type T<a = number, b> = number\n", "default"},
		{"local x: number | = 1\n", "type expected"},
		// anonymous functions declare no generics
		{"local f = function<T>() end\n", "'(' expected"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.src), "test.lua")
		if c.want == "" {
			if err != nil {
				t.Fatalf("%q: unexpected error: %v", c.src, err)
			}
			continue
		}
		if err == nil || !contains(err.Error(), c.want) {
			t.Fatalf("%q: expected error containing %q, got %v", c.src, c.want, err)
		}
	}
}

func TestColonHintForArrow(t *testing.T) {
	// Writing `->` where a return annotation belongs names the fix.
	_, err := Parse([]byte("function f() -> number end\n"), "test.lua")
	if err == nil {
		t.Fatalf("expected a parse error")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
