package runtime

import "testing"

func TestTableShiftSparseBoundary(t *testing.T) {
	e := NewWithLibraries(TableLibrary)
	v := libStdList(String("a"), String("b"), String("c"))
	tbl := v.Table()
	tbl.Set(Int(2), Nil)
	tbl.Set(Int(5), String("old"))
	tbl.Set(Int(4), String("d"))
	libStdCallN(t, e, "table", "insert", v, Int(1), Nil)
	for i, want := range []Value{Nil, String("a"), Nil, String("c"), String("d")} {
		if got := tbl.Get(Int(int64(i + 1))); !RawEqual(got, want) {
			t.Fatalf("insert: index %d = %v, want %v", i+1, got, want)
		}
	}
	libStdStr(t, libStdCall(t, e, "table", "remove", v, Int(2)), "a")
	libStdStr(t, tbl.Get(Int(4)), "d")
	if tbl.Len() != 4 || !tbl.Get(Int(5)).IsNil() {
		t.Fatalf("remove left old boundary populated")
	}
}

func TestTablePackKeepsSparseValues(t *testing.T) {
	e := NewWithLibraries(TableLibrary)
	v := libStdCall(t, e, "table", "pack", String("a"), Nil, String("c"), Nil)
	libStdNum(t, v.Table().Get(String("n")), 4)
	if v.Table().Len() != 1 {
		t.Fatalf("packed table border = %d, want 1", v.Table().Len())
	}
	out := libStdCallN(t, e, "table", "unpack", v, Int(1), Int(4))
	if len(out) != 4 || !out[1].IsNil() || !out[3].IsNil() {
		t.Fatalf("unpack lost holes: %v", out)
	}
	libStdStr(t, out[0], "a")
	libStdStr(t, out[2], "c")
}

func TestTableSortCallbacksKeepSnapshot(t *testing.T) {
	e := NewWithLibraries(TableLibrary)
	v := libStdList(Int(3), Int(1), Int(2))
	cmp := NewClosure(func(_ *Env, args []Value) []Value {
		libStdItems(t, v, Int(3), Int(1), Int(2))
		return []Value{Bool(args[0].Num() < args[1].Num())}
	}, "test compare")
	libStdCallN(t, e, "table", "sort", v, cmp)
	libStdItems(t, v, Int(1), Int(2), Int(3))
}
