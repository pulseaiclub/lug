package runtime

import "testing"

// utf8TestEnv builds an env with the libraries utf8's tests need.
func utf8TestEnv(t *testing.T) *Env {
	t.Helper()
	return NewWithLibraries(BaseLibrary, StringLibrary, installUTF8)
}

func TestUtf8Char(t *testing.T) {
	e := utf8TestEnv(t)
	// round-trips across every encoding width, 1 through 6 bytes
	cases := []struct {
		cp  int64
		enc string
	}{
		{0x0000000, "\x00"},
		{0x000007F, "\x7F"},
		{0x0000080, "\xC2\x80"},
		{0x00007FF, "\xDF\xBF"},
		{0x0000800, "\xE0\xA0\x80"},
		{0x000FFFF, "\xEF\xBF\xBF"},
		{0x0010000, "\xF0\x90\x80\x80"},
		{0x010FFFF, "\xF4\x8F\xBF\xBF"},
		{0x0200000, "\xF8\x88\x80\x80\x80"},
		{0x4000000, "\xFC\x84\x80\x80\x80\x80"},
		{0x7FFFFFFF, "\xFD\xBF\xBF\xBF\xBF\xBF"},
	}
	for _, c := range cases {
		libStdStr(t, libStdCall(t, e, "utf8", "char", Int(c.cp)), c.enc)
		libStdNum(t, libStdCall(t, e, "utf8", "codepoint", String(c.enc)), float64(c.cp))
	}

	// several arguments concatenate; numeric strings count as integers
	libStdStr(t, libStdCall(t, e, "utf8", "char", Int(104), Int(233), Int(108)), "hél")
	libStdStr(t, libStdCall(t, e, "utf8", "char", String("65")), "A")
	libStdStr(t, libStdCall(t, e, "utf8", "char"), "")

	libStdErr(t, "bad argument #1 to 'char' (value out of range)", func() {
		libStdCall(t, e, "utf8", "char", Int(-1))
	})
	libStdErr(t, "bad argument #2 to 'char' (value out of range)", func() {
		libStdCall(t, e, "utf8", "char", Int(65), Int(0x80000000))
	})
	libStdErr(t, "bad argument #1 to 'char' (value out of range)", func() {
		libStdCall(t, e, "utf8", "char", Number(65.5))
	})
	libStdErr(t, "bad argument #1 to 'char' (number expected, got string)", func() {
		libStdCall(t, e, "utf8", "char", String("x"))
	})
	libStdErr(t, "bad argument #1 to 'char' (number expected, got table)", func() {
		libStdCall(t, e, "utf8", "char", TableVal(NewTable()))
	})
}

func TestUtf8Codepoint(t *testing.T) {
	e := utf8TestEnv(t)
	call := func(args ...Value) Value {
		return libStdCall(t, e, "utf8", "codepoint", args...)
	}
	callN := func(args ...Value) []Value {
		return libStdCallN(t, e, "utf8", "codepoint", args...)
	}

	// single default position and explicit ranges
	s := String("héllo") // h=1, é=2..3, l=4, l=5, o=6
	libStdNum(t, call(s), 104)
	libStdNum(t, call(s, Int(4)), 108)
	r := callN(s, Int(1), Int(2))
	if len(r) != 2 {
		t.Fatalf("codepoint(s, 1, 2) returned %d values, want 2", len(r))
	}
	libStdNum(t, r[0], 104)
	libStdNum(t, r[1], 233)
	// ranges cover character START positions: bytes 2..3 hold only é's start
	r = callN(s, Int(2), Int(3))
	if len(r) != 1 {
		t.Fatalf("codepoint(s, 2, 3) returned %d values, want 1", len(r))
	}
	libStdNum(t, r[0], 233)
	r = callN(s, Int(2), Int(4))
	if len(r) != 2 {
		t.Fatalf("codepoint(s, 2, 4) returned %d values, want 2", len(r))
	}
	libStdNum(t, r[0], 233)
	libStdNum(t, r[1], 108)
	if r = callN(s, Int(2), Int(1)); len(r) != 0 { // empty range
		t.Fatalf("codepoint(s, 2, 1) returned %d values, want none", len(r))
	}

	// strict mode rejects surrogates and overlong encodings; lax accepts both
	surrogate := String("\xED\xA0\x80")
	libStdErr(t, "invalid UTF-8 code", func() { call(surrogate) })
	libStdNum(t, call(surrogate, Nil, Nil, True), 0xD800)
	overlong := String("\xC0\x80")
	libStdErr(t, "invalid UTF-8 code", func() { call(overlong) })
	libStdNum(t, call(overlong, Nil, Nil, True), 0)
	libStdErr(t, "invalid UTF-8 code", func() { call(String("\xC3")) }) // truncated
	// stray continuation at byte 3; j defaults to i, so give an explicit range
	libStdErr(t, "invalid UTF-8 code", func() { call(String("ab\x80cd"), Int(1), Int(3)) })
	libStdErr(t, "invalid UTF-8 code", func() { call(String("\xFE")) })

	// bounds errors
	libStdErr(t, "bad argument #2 to 'codepoint' (out of bounds)", func() { call(s, Int(0)) })
	libStdErr(t, "bad argument #2 to 'codepoint' (out of bounds)", func() { call(String("abc"), Int(5)) })
	libStdErr(t, "bad argument #3 to 'codepoint' (out of bounds)", func() { call(String("abc"), Int(4)) })
	libStdErr(t, "bad argument #3 to 'codepoint' (out of bounds)", func() { call(String("abc"), Int(1), Int(4)) })

	// non-integer positions
	libStdErr(t, "bad argument #2 to 'codepoint' (number has no integer representation)", func() { call(s, Number(1.5)) })
	libStdErr(t, "bad argument #2 to 'codepoint' (number expected, got string)", func() { call(s, String("x")) })
}

func TestUtf8Len(t *testing.T) {
	e := utf8TestEnv(t)
	callN := func(args ...Value) []Value {
		return libStdCallN(t, e, "utf8", "len", args...)
	}
	count := func(want int64, args ...Value) {
		t.Helper()
		r := callN(args...)
		if len(r) != 1 {
			t.Fatalf("len returned %d values, want 1 (%v)", len(r), r)
		}
		libStdNum(t, r[0], float64(want))
	}

	count(5, String("héllo"))
	count(3, String("日本語"))
	count(0, String(""))
	count(4, String("héllo"), Int(2))
	count(1, String("héllo"), Int(2), Int(3))
	count(1, String("héllo"), Int(1), Int(1)) // a sequence may extend past j
	count(0, String("abc"), Int(2), Int(1))   // empty range
	count(0, String("abc"), Int(4))           // i = len+1, empty range

	// malformed input: nil plus the position of the bad sequence
	r := callN(String("\xC3\x28")) // truncated 2-byte sequence at byte 1
	if len(r) != 2 || !r[0].IsNil() {
		t.Fatalf("len('\\xC3\\x28') = %v, want nil, 1", r)
	}
	libStdNum(t, r[1], 1)
	r = callN(String("ab\x80cd")) // stray continuation at byte 3
	if len(r) != 2 || !r[0].IsNil() {
		t.Fatalf("len('ab\\x80cd') = %v, want nil, 3", r)
	}
	libStdNum(t, r[1], 3)
	r = callN(String("\xF0\x9F\x98")) // truncated 4-byte sequence
	if len(r) != 2 || !r[0].IsNil() {
		t.Fatalf("len(truncated 4-byte) = %v, want nil, 1", r)
	}
	libStdNum(t, r[1], 1)

	// lax counts surrogates and overlong encodings
	r = callN(String("\xED\xA0\x80"))
	if len(r) != 2 || !r[0].IsNil() {
		t.Fatalf("strict len of surrogate = %v, want nil, 1", r)
	}
	libStdNum(t, r[1], 1)
	count(1, String("\xED\xA0\x80"), Nil, Nil, True)
	count(1, String("\xC0\x80"), Nil, Nil, True)
	r = callN(String("\xC3"), Nil, Nil, True) // lax does not fix truncation
	if len(r) != 2 || !r[0].IsNil() {
		t.Fatalf("lax len of truncated sequence = %v, want nil, 1", r)
	}

	// bounds errors
	libStdErr(t, "bad argument #2 to 'len' (out of bounds)", func() { callN(String("abc"), Int(5)) })
	libStdErr(t, "bad argument #2 to 'len' (out of bounds)", func() { callN(String("abc"), Int(0)) })
	libStdErr(t, "bad argument #3 to 'len' (out of bounds)", func() { callN(String("abc"), Int(1), Int(4)) })
}

func TestUtf8Offset(t *testing.T) {
	e := utf8TestEnv(t)
	s := "héllo" // h=1, é=2..3, l=4, l=5, o=6
	off := func(n int64, extra ...Value) Value {
		return libStdCall(t, e, "utf8", "offset", append([]Value{String(s), Int(n)}, extra...)...)
	}

	// forward: position of the n-th character
	libStdNum(t, off(1), 1)
	libStdNum(t, off(2), 2)
	libStdNum(t, off(3), 4)
	libStdNum(t, off(5), 6)
	if v := off(6); !v.IsNil() {
		t.Fatalf("offset(s, 6) = %s, want nil", ToString(v))
	}
	// backward from the end (i defaults to len+1)
	libStdNum(t, off(-1), 6) // start of the last character
	libStdNum(t, off(-2), 5)
	libStdNum(t, off(-5), 1)
	if v := off(-6); !v.IsNil() {
		t.Fatalf("offset(s, -6) = %s, want nil", ToString(v))
	}
	// zero: start of the character containing byte i
	libStdNum(t, off(0, Int(1)), 1)
	libStdNum(t, off(0, Int(2)), 2)
	libStdNum(t, off(0, Int(3)), 2) // inside é
	libStdNum(t, off(0, Int(4)), 4)
	libStdNum(t, off(0, Int(6)), 6)
	if v := off(0, Int(7)); !v.IsNil() { // i = len+1
		t.Fatalf("offset(s, 0, 7) = %s, want nil", ToString(v))
	}
	// explicit start positions
	libStdNum(t, off(1, Int(4)), 4)
	libStdNum(t, off(2, Int(4)), 5)
	libStdNum(t, off(3, Int(4)), 6)
	libStdNum(t, off(1, Int(3)), 4) // i inside é: move past it
	if v := off(1, Int(7)); !v.IsNil() {
		t.Fatalf("offset(s, 1, 7) = %s, want nil", ToString(v))
	}

	// 5- and 6-byte characters
	s5 := libStdCall(t, e, "utf8", "char", Int(0x200000)) // 5 bytes
	libStdNum(t, libStdCall(t, e, "utf8", "offset", s5, Int(1)), 1)
	if v := libStdCall(t, e, "utf8", "offset", s5, Int(2)); !v.IsNil() {
		t.Fatalf("offset(5-byte char, 2) = %s, want nil", ToString(v))
	}
	libStdNum(t, libStdCall(t, e, "utf8", "offset", s5, Int(-1)), 1)
	libStdNum(t, libStdCall(t, e, "utf8", "offset", s5, Int(0), Int(5)), 1)
	s6 := libStdCall(t, e, "utf8", "char", Int(0x7FFFFFFF)) // 6 bytes
	libStdNum(t, libStdCall(t, e, "utf8", "offset", s6, Int(-1)), 1)
	if v := libStdCall(t, e, "utf8", "offset", s6, Int(0), Int(7)); !v.IsNil() {
		t.Fatalf("offset(6-byte char, 0, 7) = %s, want nil", ToString(v))
	}

	// bounds and coercion errors
	libStdErr(t, "bad argument #3 to 'offset' (out of bounds)", func() { off(1, Int(0)) })
	libStdErr(t, "bad argument #3 to 'offset' (out of bounds)", func() { off(1, Int(8)) })
	libStdErr(t, "bad argument #2 to 'offset' (number has no integer representation)", func() {
		libStdCall(t, e, "utf8", "offset", String(s), Number(1.5))
	})
	libStdErr(t, "bad argument #2 to 'offset' (number expected, got nil)", func() {
		libStdCall(t, e, "utf8", "offset", String(s))
	})
}

func TestUtf8Charpattern(t *testing.T) {
	e := utf8TestEnv(t)
	pat := String("[\x00-\x7F\xC2-\xFD][\x80-\xBF]*")
	libStdStr(t, Index(e, e.Get("utf8"), String("charpattern")), pat.Str())

	// string.find walks "héllo" one character at a time via charpattern
	s := "héllo"
	var chars []string
	for pos := int64(1); ; {
		m := libStdCallN(t, e, "string", "find", String(s), pat, Int(pos))
		if len(m) == 0 || m[0].IsNil() {
			break
		}
		start, end := int64(m[0].Num()), int64(m[1].Num())
		chars = append(chars, s[start-1:end])
		pos = end + 1
	}
	if len(chars) != 5 {
		t.Fatalf("charpattern split %q into %d pieces (%q), want 5", s, len(chars), chars)
	}
	want := []string{"h", "é", "l", "l", "o"}
	for i, w := range want {
		if chars[i] != w {
			t.Fatalf("char %d = %q, want %q", i+1, chars[i], w)
		}
	}
}
