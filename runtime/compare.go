package runtime

// LT reports a < b. Numbers and strings compare directly; other types go
// through the __lt metamethod or raise an error.
func LT(env *Env, a, b Value) bool {
	if a.kind == KindNumber && b.kind == KindNumber {
		return a.num < b.num
	}
	if a.kind == KindString && b.kind == KindString {
		return a.str < b.str
	}
	if r, ok := metaBin(env, "__lt", a, b); ok {
		return r.Truth()
	}
	Errorf("attempt to compare %s with %s", a.Type(), b.Type())
	return false
}

// LE reports a <= b.
func LE(env *Env, a, b Value) bool {
	if a.kind == KindNumber && b.kind == KindNumber {
		return a.num <= b.num
	}
	if a.kind == KindString && b.kind == KindString {
		return a.str <= b.str
	}
	if r, ok := metaBin(env, "__le", a, b); ok {
		return r.Truth()
	}
	Errorf("attempt to compare %s with %s", a.Type(), b.Type())
	return false
}

// EQ reports a == b. Tables and userdata compare by identity first, then
// through __eq only when both operands expose the same metamethod function.
// Lua does not call an equality metamethod from just one operand.
func EQ(env *Env, a, b Value) bool {
	if a.kind == b.kind {
		switch a.kind {
		case KindTable, KindUserdata:
			if RawEqual(a, b) {
				return true
			}
			h := equalMeta(a, "__eq")
			if h.IsNil() || !RawEqual(h, equalMeta(b, "__eq")) {
				return false
			}
			return Call1(env, h, []Value{a, b}).Truth()
		}
	}
	return RawEqual(a, b)
}

func equalMeta(v Value, event string) Value {
	if m := MetaOf(v); m != nil {
		if h := m.Get(String(event)); h.kind == KindFunction {
			return h
		}
	}
	return Nil
}
