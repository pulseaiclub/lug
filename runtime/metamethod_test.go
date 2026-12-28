package runtime

import "testing"

func TestIndexCycleReturnsLuaError(t *testing.T) {
	e := NewCore()
	a, b := NewTable(), NewTable()
	ma, mb := NewTable(), NewTable()
	ma.Set(String("__index"), TableVal(b))
	mb.Set(String("__index"), TableVal(a))
	a.SetMetatable(ma)
	b.SetMetatable(mb)
	err := Protect(func() { Index(e, TableVal(a), String("missing")) })
	if err == nil {
		t.Fatal("expected __index cycle error")
	}
}

func TestNewIndexCycleReturnsLuaError(t *testing.T) {
	e := NewCore()
	a, b := NewTable(), NewTable()
	ma, mb := NewTable(), NewTable()
	ma.Set(String("__newindex"), TableVal(b))
	mb.Set(String("__newindex"), TableVal(a))
	a.SetMetatable(ma)
	b.SetMetatable(mb)
	err := Protect(func() { SetIndex(e, TableVal(a), String("missing"), Int(1)) })
	if err == nil {
		t.Fatal("expected __newindex cycle error")
	}
}

func TestMetamethodNilResultIsPresent(t *testing.T) {
	e := NewCore()
	meta := NewTable()
	meta.Set(String("__add"), NewClosure(func(*Env, []Value) []Value { return []Value{Nil} }, "nil-add"))
	v := TableVal(NewTable())
	v.Table().SetMetatable(meta)
	if got := Add(e, v, v); !got.IsNil() {
		t.Fatalf("__add result = %s, want nil", ToString(got))
	}
}

func TestMetaEqualRequiresSameFunction(t *testing.T) {
	e := NewCore()
	a, b := NewTable(), NewTable()
	ma, mb := NewTable(), NewTable()
	ma.Set(String("__eq"), NewClosure(func(*Env, []Value) []Value { return []Value{True} }, "eq-a"))
	mb.Set(String("__eq"), NewClosure(func(*Env, []Value) []Value { return []Value{True} }, "eq-b"))
	a.SetMetatable(ma)
	b.SetMetatable(mb)
	if EQ(e, TableVal(a), TableVal(b)) {
		t.Fatal("different __eq functions must not be called")
	}
}

func TestStringByteEmptyReturnsOneNil(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	byteFn := Index(e, e.Get("string"), String("byte"))
	got := Call(e, byteFn, []Value{String("")})
	if len(got) != 1 || !got[0].IsNil() {
		t.Fatalf("string.byte('') returned %d values, want one nil", len(got))
	}
}
