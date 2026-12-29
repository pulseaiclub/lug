package runtime

import (
	"math"
	"reflect"
	"sort"
)

type orderEntry struct {
	key Value
	seq uint64
}

// Table is a Lua table: a dense 1-based array part plus hash parts keyed by
// type. Splitting the hash part by key type keeps the hot paths (string keys
// like t.name, integer keys like t[i]) allocation-free and map-overhead low.
//
// The hash part keeps insertion order so pairs() iterates deterministically
// (Lua leaves the order unspecified; being deterministic makes script
// programs reproducible and testable).
type Table struct {
	arr     []Value // dense array part, index 0 == Lua index 1
	strs    map[string]Value
	nums    map[float64]Value
	misc    map[any]Value  // bool, *Table, *Closure, *Userdata, *Coroutine keys
	order   []orderEntry   // hash keys in insertion order; nil key for deleted slots
	ordPos  map[any]int    // live ordKey -> index in order
	deleted map[any]uint64 // deleted key identity -> insertion sequence
	nextSeq uint64
	meta    *Table
}

// NewTable creates an empty table.
func NewTable() *Table { return &Table{} }

// NewTableCap creates an empty table with room for narr sequential values and
// nrec non-sequential keys, like lua_createtable. Presizing avoids repeated
// growth of the array part and the insertion-order bookkeeping. Hints ≤ 0 are
// ignored.
func NewTableCap(narr, nrec int) *Table {
	t := &Table{}
	if narr > 0 {
		t.arr = make([]Value, 0, narr)
	}
	if nrec > 0 {
		t.order = make([]orderEntry, 0, nrec)
		t.ordPos = make(map[any]int, nrec)
	}
	return t
}

// Metatable returns the table's metatable, or nil.
func (t *Table) Metatable() *Table { return t.meta }

// SetMetatable sets the table's metatable (nil to clear).
func (t *Table) SetMetatable(m *Table) { t.meta = m }

// ordKey is the comparable map key used for order bookkeeping.
func ordKey(k Value) any {
	switch k.kind {
	case KindString:
		return k.str
	case KindNumber:
		return k.num
	case KindBool:
		return k.num != 0
	default:
		return k.ptr
	}
}

func arrIndex(f float64, n int) (int, bool) {
	if f >= 1 && f <= float64(n) && f == math.Trunc(f) {
		return int(f) - 1, true
	}
	return 0, false
}

// hashKey is the map key for the misc part. Only used for non-string,
// non-number keys.
func hashKey(k Value) any {
	if k.kind == KindBool {
		return k.num != 0
	}
	return k.ptr
}

// cursorKey identifies a key for the deleted-key iterator cursor without
// keeping referenced objects alive. Scalar keys use their exact value; table,
// closure, userdata and coroutine keys use their address as a uintptr. A live
// caller still holds the key while iterating, so its address cannot be reused.
func cursorKey(k Value) any {
	switch k.kind {
	case KindString:
		return struct {
			kind  Kind
			value string
		}{k.kind, k.str}
	case KindNumber:
		return struct {
			kind  Kind
			value float64
		}{k.kind, k.num}
	case KindBool:
		return struct {
			kind  Kind
			value bool
		}{k.kind, k.num != 0}
	default:
		if k.ptr == nil {
			return struct {
				kind  Kind
				value uintptr
			}{k.kind, 0}
		}
		return struct {
			kind  Kind
			value uintptr
		}{k.kind, reflect.ValueOf(k.ptr).Pointer()}
	}
}

func (t *Table) removeFromOrder(k Value) {
	key := ordKey(k)
	i, ok := t.ordPos[key]
	if !ok {
		return
	}
	delete(t.ordPos, key)
	seq := t.order[i].seq
	t.order[i].key = Nil
	if len(t.ordPos) == 0 {
		t.order = t.order[:0]
		t.deleted = nil
		return
	}
	// Lua permits deleting the current key during pairs. Keep its cursor
	// sequence without keeping the key (or its referenced object graph) alive.
	if t.deleted == nil {
		t.deleted = make(map[any]uint64)
	}
	t.deleted[cursorKey(k)] = seq
}

// compactOrder drops deleted slots from the insertion-order slice. Sequence
// numbers are preserved, so cursors of iterators holding a deleted key remain
// valid across compaction.
func (t *Table) compactOrder() {
	old := t.order
	live := old[:0]
	for _, entry := range old {
		if !entry.key.IsNil() {
			t.ordPos[ordKey(entry.key)] = len(live)
			live = append(live, entry)
		}
	}
	clear(old[len(live):])
	t.order = live
}

func (t *Table) addToOrder(k Value) {
	if t.ordPos == nil {
		t.ordPos = make(map[any]int)
	}
	if len(t.deleted) != 0 {
		delete(t.deleted, cursorKey(k))
	}
	// Only adding new keys invalidates iteration. Compact here, not during
	// deletion, so nested iterators can resume from deleted keys.
	if len(t.order) > 0 && len(t.order) >= 2*len(t.ordPos) {
		t.compactOrder()
	}
	t.nextSeq++
	t.ordPos[ordKey(k)] = len(t.order)
	t.order = append(t.order, orderEntry{key: k, seq: t.nextSeq})
}

// Get returns t[k] without invoking metamethods. Missing keys return nil.
func (t *Table) Get(k Value) Value {
	switch k.kind {
	case KindNil:
		return Nil
	case KindString:
		if t.strs != nil {
			return t.strs[k.str]
		}
	case KindNumber:
		if idx, ok := arrIndex(k.num, len(t.arr)); ok {
			return t.arr[idx]
		}
		if t.nums != nil {
			return t.nums[k.num]
		}
	default:
		if t.misc != nil {
			return t.misc[hashKey(k)]
		}
	}
	return Nil
}

// Set performs t[k] = v. Setting a key to nil removes it. nil and NaN keys
// raise errors, like Lua.
func (t *Table) Set(k, v Value) {
	if k.kind == KindNil {
		ErrorString("table index is nil")
	}
	if k.kind == KindNumber && math.IsNaN(k.num) {
		ErrorString("table index is NaN")
	}
	switch k.kind {
	case KindString:
		if v.IsNil() {
			if t.strs != nil {
				delete(t.strs, k.str)
				t.removeFromOrder(k)
			}
			return
		}
		if t.strs == nil {
			t.strs = make(map[string]Value)
		}
		if _, exists := t.strs[k.str]; !exists {
			t.addToOrder(k)
		}
		t.strs[k.str] = v
	case KindNumber:
		i := int(k.num)
		if k.num == float64(i) && i >= 1 && i <= len(t.arr) {
			t.arr[i-1] = v
			for len(t.arr) > 0 && t.arr[len(t.arr)-1].IsNil() {
				t.arr = t.arr[:len(t.arr)-1]
			}
			return
		}
		// A sparse key can still live in nums at the array boundary.
		if v.IsNil() || k.num == float64(len(t.arr)+1) {
			if t.nums != nil {
				delete(t.nums, k.num)
				t.removeFromOrder(k)
			}
			if !v.IsNil() {
				if len(t.deleted) != 0 {
					delete(t.deleted, cursorKey(k))
				}
				t.arr = append(t.arr, v)
			}
			return
		}
		if t.nums == nil {
			t.nums = make(map[float64]Value)
		}
		if _, exists := t.nums[k.num]; !exists {
			t.addToOrder(k)
		}
		t.nums[k.num] = v
	default:
		if v.IsNil() {
			if t.misc != nil {
				delete(t.misc, hashKey(k))
				t.removeFromOrder(k)
			}
			return
		}
		if t.misc == nil {
			t.misc = make(map[any]Value)
		}
		hk := hashKey(k)
		if _, exists := t.misc[hk]; !exists {
			t.addToOrder(k)
		}
		t.misc[hk] = v
	}
}

// Len returns a valid border of the table (the length of the dense array
// part; the array part never contains nil holes at its tail).
func (t *Table) Len() int { return len(t.arr) }

// Next implements the pairs iteration protocol: given the previous key it
// returns the next key/value pair. prev == Nil starts iteration.
func (t *Table) Next(prev Value) (Value, Value, bool) {
	arrFrom := 0
	if !prev.IsNil() {
		if prev.kind == KindNumber && prev.num == math.Trunc(prev.num) && prev.num >= 1 && prev.num <= float64(len(t.arr)) {
			arrFrom = int(prev.num)
		} else {
			arrFrom = len(t.arr)
		}
	}
	for i := arrFrom; i < len(t.arr); i++ {
		if !t.arr[i].IsNil() {
			return Number(float64(i + 1)), t.arr[i], true
		}
	}
	start := t.orderStart(prev)
	for i := start; i < len(t.order); i++ {
		k := t.order[i].key
		if k.IsNil() {
			continue
		}
		if v := t.Get(k); !v.IsNil() {
			return k, v, true
		}
	}
	return Nil, Nil, false
}

// orderStart returns the index in order where iteration resumes after prev.
// Live keys resume at the next slot; deleted keys use their preserved
// insertion sequence and resume before the first entry inserted after them.
func (t *Table) orderStart(prev Value) int {
	if !prev.IsNil() {
		if t.ordPos != nil {
			if i, ok := t.ordPos[ordKey(prev)]; ok {
				return i + 1
			}
		}
		if t.deleted != nil {
			if seq, ok := t.deleted[cursorKey(prev)]; ok {
				return sort.Search(len(t.order), func(i int) bool {
					return t.order[i].seq > seq
				})
			}
		}
	}
	return 0
}

func (t *Table) orderPos(k Value) int {
	if t.ordPos == nil {
		return -1
	}
	if i, ok := t.ordPos[ordKey(k)]; ok {
		return i
	}
	return -1
}

// Userdata wraps a Go value for Lua. Field and method access goes through
// reflection (see reflect.go); a metatable can override it.
type Userdata struct {
	Data  any
	meta  *Table
	cache map[string]Value // cached method wrappers
}

// NewUserdata wraps a Go value.
func NewUserdata(data any) *Userdata { return &Userdata{Data: data} }

// Metatable returns the userdata's metatable, or nil.
func (u *Userdata) Metatable() *Table { return u.meta }

// SetMetatable sets the userdata's metatable.
func (u *Userdata) SetMetatable(m *Table) { u.meta = m }

// UserdataVal returns a userdata Value wrapping u.
func UserdataVal(u *Userdata) Value { return Value{kind: KindUserdata, ptr: u} }
