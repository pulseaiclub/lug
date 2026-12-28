package runtime

import "testing"

func TestTableDeletedKeysAndNext(t *testing.T) {
	tab := NewTable()
	keys := []Value{String("keep"), TableVal(NewTable()), UserdataVal(NewUserdata(1)),
		NewClosure(baseNext, "next"), String("gone"), True, Int(99), String("last")}
	for _, k := range keys {
		tab.Set(k, True)
	}
	for i, k := range keys[1:] {
		tab.Set(k, Nil)
		if _, ok := tab.ordPos[ordKey(k)]; ok {
			t.Fatalf("ordPos retained %v", k)
		}
		for _, slot := range tab.order[:cap(tab.order)] {
			if slot.key == k {
				t.Fatalf("order retained %v", k)
			}
		}
		next, _, ok := tab.Next(k)
		if next != Arg(keys, i+2) || ok == next.IsNil() {
			t.Fatalf("next after deleting %v: got %v, %v", k, next, ok)
		}
	}
	for i := range 1000 {
		k := Int(int64(i + 10))
		tab.Set(k, True)
		tab.Set(k, Nil)
	}
	if len(tab.order) > 10 {
		t.Fatalf("unbounded order after churn: %d", len(tab.order))
	}
	tab.Set(keys[1], True)
	if k, _, _ := tab.Next(keys[0]); k != keys[1] {
		t.Fatalf("reinserted key missing: %v", k)
	}
	if _, _, ok := tab.Next(keys[1]); ok {
		t.Fatal("duplicate key after reinsertion")
	}
}

func TestTableSparseKeyAtArrayBoundary(t *testing.T) {
	for _, value := range []Value{Nil, True} {
		tab := NewTable()
		tab.Set(String("first"), True)
		tab.Set(Int(2), True)
		tab.Set(Int(1), True)
		tab.Set(Int(2), value)
		if got := tab.Get(Int(2)); got != value {
			t.Fatalf("key 2: got %v, want %v", got, value)
		}
		if tab.orderPos(Int(2)) != -1 && value == True {
			t.Fatal("array key still in hash order")
		}
		if got, _, _ := tab.Next(Int(int64(tab.Len()))); got != String("first") {
			t.Fatalf("after array: got %v, want first", got)
		}
		if _, _, ok := tab.Next(String("first")); ok {
			t.Fatal("stale hash entry")
		}
	}
}

func TestTableDeletedCursorSurvivesCompaction(t *testing.T) {
	tab := NewTable()
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		tab.Set(String(key), True)
	}
	// Delete a middle run so the next insertion compacts order.
	for _, key := range []string{"b", "c", "d"} {
		tab.Set(String(key), Nil)
	}
	tab.Set(String("f"), True)
	if len(tab.order) != 3 {
		t.Fatalf("order did not compact: %v", tab.order)
	}
	next, _, ok := tab.Next(String("b"))
	if !ok || next != String("e") {
		t.Fatalf("next after deleted key across compaction = %v, %v; want e", next, ok)
	}
}
