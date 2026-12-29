package runtime

import "testing"

func TestNewTableCap(t *testing.T) {
	// Presized tables start exactly like plain empty tables, whatever the hint.
	for _, tc := range []struct{ narr, nrec int }{{0, 0}, {-1, -1}, {4, 0}, {0, 4}, {3, 5}} {
		tbl := NewTableCap(tc.narr, tc.nrec)
		if tbl.Len() != 0 {
			t.Fatalf("NewTableCap(%d,%d): Len = %d, want 0", tc.narr, tc.nrec, tbl.Len())
		}
		if !tbl.Get(String("k")).IsNil() {
			t.Fatalf("NewTableCap(%d,%d): Get on empty table is not nil", tc.narr, tc.nrec)
		}
	}

	// Filling past the hint grows normally and keeps insertion order.
	tbl := NewTableCap(3, 3)
	for i := 1; i <= 5; i++ {
		tbl.Set(Number(float64(i)), Int(int64(i*i)))
	}
	tbl.Set(String("name"), String("x"))
	tbl.Set(Number(42), Int(1))
	if got := tbl.Len(); got != 5 {
		t.Fatalf("Len = %d, want 5", got)
	}
	for i := 1; i <= 5; i++ {
		if got := tbl.Get(Number(float64(i))); got != Int(int64(i*i)) {
			t.Fatalf("t[%d] = %v, want %d", i, got, i*i)
		}
	}
	var keys []Value
	for k, _, ok := tbl.Next(Nil); ok; k, _, ok = tbl.Next(k) {
		keys = append(keys, k)
	}
	want := []Value{Number(1), Number(2), Number(3), Number(4), Number(5), String("name"), Number(42)}
	if len(keys) != len(want) {
		t.Fatalf("iteration produced %d keys, want %d", len(keys), len(want))
	}
	for i, k := range want {
		if keys[i] != k {
			t.Fatalf("iteration key %d = %v, want %v", i, keys[i], k)
		}
	}

	// Removing a key keeps the iterator protocol intact on a presized table.
	tbl.Set(String("name"), Nil)
	if _, _, ok := tbl.Next(Number(5)); !ok {
		t.Fatal("Next after array tail should continue into hash part")
	}
}
