package runtime

import "strings"

// installUTF8 registers the "utf8" library: Lua 5.4's UTF-8 support
// (char, codepoint, len, offset and the charpattern string). The codec
// follows Lua rather than Go's unicode/utf8: encodings up to six bytes
// (codepoints to 0x7FFFFFFF) are structurally valid, while strict decoding
// (the default) still rejects overlong encodings and surrogates, like Lua.
func installUTF8(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "utf8."+name)) }
	reg("char", utf8Char)
	reg("codepoint", utf8Codepoint)
	reg("len", utf8Len)
	reg("offset", utf8Offset)
	lib.Set(String("charpattern"), String(utf8Charpattern))
	e.Set("utf8", TableVal(lib))
}

// utf8Charpattern matches one UTF-8 character, as far as a Lua pattern can:
// any non-continuation lead byte followed by continuation bytes.
const utf8Charpattern = "[\x00-\x7F\xC2-\xFD][\x80-\xBF]*"

// utf8Max is the largest codepoint utf8.char accepts (Lua's utf8 limit).
const utf8Max = 0x7FFFFFFF

// utf8MinCP[b] is the smallest codepoint whose canonical encoding needs b
// bytes; encodings that short carrying a smaller value are overlong.
var utf8MinCP = [8]uint32{0, 0, 0x80, 0x800, 0x10000, 0x200000, 0x4000000}

// utf8Char builds the string holding the UTF-8 encoding of each integer
// argument, each in [0, 0x7FFFFFFF].
func utf8Char(env *Env, args []Value) []Value {
	// ASCII numbers can be written directly to the resulting string.
	ascii := true
	for _, arg := range args {
		if arg.kind != KindNumber || !(arg.num >= 0 && arg.num < 128) || arg.num != float64(byte(arg.num)) {
			ascii = false
			break
		}
	}
	if ascii {
		var b strings.Builder
		b.Grow(len(args))
		for _, arg := range args {
			b.WriteByte(byte(arg.num))
		}
		return []Value{String(b.String())}
	}
	b := make([]byte, 0, len(args)*4)
	for k := range args {
		cp, ok := toInt64(Arg(args, k))
		if !ok {
			if _, num := ToNumber(Arg(args, k)); num {
				Errorf("bad argument #%d to 'char' (value out of range)", k+1)
			}
			Errorf("bad argument #%d to 'char' (number expected, got %s)", k+1, Arg(args, k).Type())
		}
		if cp < 0 || cp > utf8Max {
			Errorf("bad argument #%d to 'char' (value out of range)", k+1)
		}
		b = utf8Encode(b, uint32(cp))
	}
	return []Value{String(string(b))}
}

// utf8Encode appends cp's encoding to b: one byte below 0x80, then 2..6
// bytes with lead bits 110/1110/.../1111110 and six bits per continuation
// byte 0x80|(x&0x3F) — Lua's width scheme, not Go's.
func utf8Encode(b []byte, x uint32) []byte {
	if x < 0x80 {
		return append(b, byte(x))
	}
	var lead byte
	var ncont int
	switch {
	case x < 0x800:
		ncont, lead = 1, 0xC0
	case x < 0x10000:
		ncont, lead = 2, 0xE0
	case x < 0x200000:
		ncont, lead = 3, 0xF0
	case x < 0x4000000:
		ncont, lead = 4, 0xF8
	default:
		ncont, lead = 5, 0xFC
	}
	b = append(b, lead|byte(x>>uint(6*ncont)))
	for i := ncont - 1; i >= 0; i-- {
		b = append(b, 0x80|byte(x>>uint(6*i))&0x3F)
	}
	return b
}

// isContByte reports whether b is a UTF-8 continuation byte (0x80..0xBF).
func isContByte(b byte) bool { return b&0xC0 == 0x80 }

// utf8DecodeAt structurally decodes the sequence starting at byte index i
// (0-based) of s, accepting all of Lua's 2..6-byte forms — including the
// overlong-only leads 0xC0/0xC1 and surrogate values, which strict mode
// (utf8Decode) flags instead. It returns the codepoint and the sequence
// size, or ok=false with size 1 for stray continuations, 0xFE/0xFF,
// truncated sequences and bad continuation bytes.
func utf8DecodeAt(s string, i int) (cp uint32, size int, ok bool) {
	if i < 0 || i >= len(s) {
		return 0, 1, false
	}
	b := s[i]
	var n int // continuation bytes expected after the lead byte
	switch {
	case b < 0x80:
		return uint32(b), 1, true
	case b < 0xC0:
		return 0, 1, false // stray continuation byte
	case b < 0xE0:
		n, cp = 1, uint32(b)&0x1F
	case b < 0xF0:
		n, cp = 2, uint32(b)&0x0F
	case b < 0xF8:
		n, cp = 3, uint32(b)&0x07
	case b < 0xFC:
		n, cp = 4, uint32(b)&0x03
	case b <= 0xFD:
		n, cp = 5, uint32(b)&0x01
	default:
		return 0, 1, false
	}
	if i+n >= len(s) {
		return 0, 1, false // truncated sequence
	}
	for k := 1; k <= n; k++ {
		c := s[i+k]
		if !isContByte(c) {
			return 0, 1, false
		}
		cp = cp<<6 | uint32(c)&0x3F
	}
	return cp, n + 1, true
}

// utf8Decode decodes at i like utf8DecodeAt; unless lax, it also rejects
// overlong encodings and surrogates (Lua's strict mode).
func utf8Decode(s string, i int, lax bool) (cp uint32, size int, ok bool) {
	cp, size, ok = utf8DecodeAt(s, i)
	if !ok || lax {
		return cp, size, ok
	}
	if size >= 2 && cp < utf8MinCP[size] {
		return cp, size, false // overlong encoding
	}
	if cp >= 0xD800 && cp <= 0xDFFF {
		return cp, size, false // surrogate
	}
	return cp, size, true
}

// utf8Int coerces args[i] to an integer with Lua's checkinteger errors.
func utf8Int(name string, args []Value, i int) int64 {
	v := Arg(args, i)
	if n, ok := toInt64(v); ok {
		return n
	}
	if _, num := ToNumber(v); num {
		Errorf("bad argument #%d to '%s' (number has no integer representation)", i+1, name)
	}
	Errorf("bad argument #%d to '%s' (number expected, got %s)", i+1, name, v.Type())
	return 0
}

// utf8OptInt coerces args[i] like utf8Int, returning def when the argument
// is absent or nil (luaL_optinteger).
func utf8OptInt(name string, args []Value, i int, def int64) int64 {
	if Arg(args, i).IsNil() {
		return def
	}
	return utf8Int(name, args, i)
}

// utf8Codepoint returns one number per codepoint of the characters starting
// at byte positions i..j (defaults 1 and i). Invalid sequences raise an
// error unless lax.
func utf8Codepoint(env *Env, args []Value) []Value {
	s := osStr("codepoint", args, 0)
	i := utf8OptInt("codepoint", args, 1, 1)
	j := utf8OptInt("codepoint", args, 2, i)
	lax := Arg(args, 3).Truth()
	if i < 1 || i > int64(len(s))+1 {
		Errorf("bad argument #2 to 'codepoint' (out of bounds)")
	}
	if j < i-1 || j > int64(len(s)) {
		Errorf("bad argument #3 to 'codepoint' (out of bounds)")
	}
	var out []Value
	for p := i; p <= j; {
		cp, size, ok := utf8Decode(s, int(p)-1, lax)
		if !ok {
			ErrorString("invalid UTF-8 code")
		}
		out = append(out, Int(int64(cp)))
		p += int64(size)
	}
	return out
}

// utf8Len counts the characters starting in the byte range i..j (defaults 1
// and len(s)); on the first invalid sequence it returns nil plus the
// position where that sequence starts.
func utf8Len(env *Env, args []Value) []Value {
	s := osStr("len", args, 0)
	i := utf8OptInt("len", args, 1, 1)
	j := utf8OptInt("len", args, 2, int64(len(s)))
	lax := Arg(args, 3).Truth()
	if i < 1 || i > int64(len(s))+1 {
		Errorf("bad argument #2 to 'len' (out of bounds)")
	}
	if j < i-1 || j > int64(len(s)) {
		Errorf("bad argument #3 to 'len' (out of bounds)")
	}
	p := i
	for p <= j && s[p-1] < 0x80 {
		p++
	}
	n := p - i
	for p <= j {
		_, size, ok := utf8Decode(s, int(p)-1, lax)
		if !ok {
			return []Value{Nil, Int(p)}
		}
		n++
		p += int64(size)
	}
	return []Value{Int(n)}
}

// utf8Offset returns the byte position where the encoding of the n-th
// character counting from position i starts; i defaults to 1 for n >= 0 and
// to len(s)+1 for n < 0. n = 0 reports the start of the character that
// contains byte i. Absent characters yield nil.
func utf8Offset(env *Env, args []Value) []Value {
	s := osStr("offset", args, 0)
	n := utf8Int("offset", args, 1)
	i := int64(1)
	if n < 0 {
		i = int64(len(s)) + 1
	}
	if !Arg(args, 2).IsNil() {
		i = utf8Int("offset", args, 2)
	}
	lenS := int64(len(s))
	if i < 1 || i > lenS+1 {
		Errorf("bad argument #3 to 'offset' (out of bounds)")
	}
	if n == 0 {
		if i == lenS+1 {
			return []Value{Nil}
		}
		p := i
		for p > 1 && isContByte(s[p-1]) {
			p--
		}
		if isContByte(s[p-1]) {
			return []Value{Nil} // never landed on a character start
		}
		return []Value{Int(p)}
	}
	if n > 0 {
		p := i
		if p <= lenS && isContByte(s[p-1]) {
			// i sits inside a character: move past that character first,
			// without counting it as one of the n steps.
			for p > 1 && isContByte(s[p-1]) {
				p--
			}
			_, size, ok := utf8DecodeAt(s, int(p)-1)
			if !ok {
				return []Value{Nil}
			}
			p += int64(size)
		}
		for k := int64(1); k < n; k++ {
			if p > lenS {
				return []Value{Nil}
			}
			_, size, ok := utf8DecodeAt(s, int(p)-1)
			if !ok {
				return []Value{Nil}
			}
			p += int64(size)
		}
		if p > lenS {
			return []Value{Nil}
		}
		return []Value{Int(p)}
	}
	// n < 0: walk back |n| characters, skipping continuation bytes.
	p := i
	for k := int64(0); k < -n; k++ {
		p--
		for p >= 1 && p <= lenS && isContByte(s[p-1]) {
			p--
		}
		if p < 1 {
			return []Value{Nil}
		}
	}
	return []Value{Int(p)}
}
