package runtime

import (
	"encoding/binary"
	"math"
	"strings"
)

// string.pack, string.unpack and string.packsize implement Lua 5.4's binary
// formats. A format string is a sequence of options:
//
//	"<" ">" "="  endianness: little, big, native (the default). The native
//	             mode is the only one that aligns items.
//	"!n"         caps the maximum alignment at n (1, 2, 4 or 8); "!1" packs
//	             without padding.
//	b B          signed/unsigned char (1 byte)
//	h H          signed/unsigned short (2 bytes)
//	i I          signed/unsigned integer; a size prefix selects 1..8 bytes
//	             (i4 by default). This runtime stores numbers as float64, so
//	             sizes beyond 8 bytes cannot round-trip and are rejected.
//	l L j J T    8-byte signed/unsigned integers (l/j/L/J; T is size_t)
//	f d n        float (4 bytes), double (8), Lua number (double, 8)
//	sN           string with an N-byte length prefix (s8 by default)
//	z            zero-terminated string
//	x            one padding byte
//
// Spaces and tabs between options are ignored. packsize refuses s and z,
// whose size depends on the value. Integers are converted through float64,
// so unpacking a value above 2^53 loses precision like every number here.

// nativeLittle reports the host byte order, the default pack mode.
var nativeLittle = func() bool {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], 1)
	return b[0] == 1
}()

// packState is the mode and alignment carried across a format string.
type packState struct {
	little   bool
	aligned  bool // alignment applies (native mode only)
	maxalign int
}

func newPackState() packState {
	return packState{little: nativeLittle, aligned: true, maxalign: 8}
}

// packOpt is one parsed format item: its code, on-disk size, signedness and
// the padding that alignment adds before it.
type packOpt struct {
	code   byte
	size   int
	signed bool
	align  int
}

// packDigits reads an optional decimal number at f[*i], advancing *i past it.
func packDigits(f string, i *int) int {
	n := 0
	for *i < len(f) && f[*i] >= '0' && f[*i] <= '9' {
		n = n*10 + int(f[*i]-'0')
		*i++
	}
	return n
}

// packAdvance consumes spaces, modes and the "!n" alignment option, and
// returns the next item's code. ok is false when the format is exhausted.
func packAdvance(name, f string, i int, st *packState) (byte, int, bool) {
	for i < len(f) {
		c := f[i]
		i++
		switch c {
		case ' ', '\t':
		case '<':
			st.little, st.aligned = true, false
		case '>':
			st.little, st.aligned = false, false
		case '=':
			st.little, st.aligned = nativeLittle, true
		case '!':
			n := packDigits(f, &i)
			if n != 1 && n != 2 && n != 4 && n != 8 {
				Errorf("bad argument #1 to '%s' (integral size (1..8) expected)", name)
			}
			st.maxalign = n
		default:
			return c, i, true
		}
	}
	return 0, i, false
}

// packItemOpt validates an item code, consuming its size prefix (for i, I
// and s), and computes its on-disk size and alignment padding. i points just
// past the code and moves past any size digits.
func packItemOpt(name, f string, i *int, c byte, st *packState) packOpt {
	var o packOpt
	o.code = c
	switch c {
	case 'b', 'B':
		o.size = 1
		o.signed = c == 'b'
	case 'h', 'H':
		o.size = 2
		o.signed = c == 'h'
	case 'i', 'I':
		o.size = packDigits(f, i)
		if o.size == 0 {
			o.size = 4
		}
		if o.size < 1 || o.size > 8 {
			Errorf("bad argument #1 to '%s' (integral size (%d) out of limits [1,8])", name, o.size)
		}
		o.signed = c == 'i'
	case 'l', 'L', 'j', 'J', 'T':
		o.size = 8
		o.signed = c == 'l' || c == 'j'
	case 'f', 'd', 'n':
		o.size = 8
		if c == 'f' {
			o.size = 4
		}
	case 's':
		o.size = packDigits(f, i)
		if o.size == 0 {
			o.size = 8
		}
		if o.size < 1 || o.size > 8 {
			Errorf("bad argument #1 to '%s' (string size (%d) out of limits [1,8])", name, o.size)
		}
	case 'z', 'x':
		o.size = 1
	default:
		Errorf("bad argument #1 to '%s' (unrecognized format option '%c')", name, c)
		return o
	}
	// Strings and padding are never aligned; everything else aligns to
	// min(item size, maximum alignment), and only in native mode.
	if st.aligned && c != 'x' && c != 'z' && c != 's' {
		o.align = min(o.size, st.maxalign)
	}
	return o
}

// packIntArg converts args[i] to an integer with Lua's rules.
func packIntArg(name string, args []Value, i int) int64 {
	v := Arg(args, i)
	if n, ok := toInt64(v); ok {
		return n
	}
	if _, ok := ToNumber(v); ok {
		Errorf("bad argument #%d to '%s' (number has no integer representation)", i+1, name)
	}
	Errorf("bad argument #%d to '%s' (number expected, got %s)", i+1, name, v.Type())
	return 0
}

// packFloatArg converts args[i] to a number.
func packFloatArg(name string, args []Value, i int) float64 {
	v := Arg(args, i)
	if f, ok := ToNumber(v); ok {
		return f
	}
	Errorf("bad argument #%d to '%s' (number expected, got %s)", i+1, name, v.Type())
	return 0
}

// packCheckRange raises "integer overflow" when v does not fit o's size and
// signedness. Widths of 8 bytes hold every int64 as-is; unsigned views keep
// the exact two's complement.
func packCheckRange(v int64, o packOpt) {
	if !o.signed && v < 0 {
		ErrorString("integer overflow")
	}
	if o.size >= 8 {
		return
	}
	if o.signed {
		hi := int64(uint64(1)<<(8*uint(o.size)-1)) - 1
		if v < -hi-1 || v > hi {
			ErrorString("integer overflow")
		}
		return
	}
	if v > int64(uint64(1)<<uint(8*o.size)-1) {
		ErrorString("integer overflow")
	}
}

// packAppendUint appends the low size bytes of v in the given byte order.
func packAppendUint(b []byte, v uint64, size int, little bool) []byte {
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	if little {
		return append(b, tmp[:size]...)
	}
	// Big endian writes the low size bytes from the most significant down.
	for i := size - 1; i >= 0; i-- {
		b = append(b, tmp[i])
	}
	return b
}

// packReadUint reads size bytes at p in the given byte order.
func packReadUint(s string, p, size int, little bool) uint64 {
	var tmp [8]byte
	if little {
		copy(tmp[:size], s[p:p+size])
	} else {
		// Big endian stores the bytes most significant first.
		for i := 0; i < size; i++ {
			tmp[size-1-i] = s[p+i]
		}
	}
	return binary.LittleEndian.Uint64(tmp[:])
}

// packNeed raises when size bytes are not available at p in s.
func packNeed(s string, p, size int) int {
	if p+size > len(s) {
		ErrorString("data string too short")
	}
	return p
}

// packPad is the alignment padding an item needs at offset off: the gap to
// the next multiple of align (none when align is 0).
func packPad(off, align int) int {
	if align == 0 {
		return 0
	}
	return (align - off%align) % align
}

// strPack implements string.pack: values follow the format, one per item.
func strPack(env *Env, args []Value) []Value {
	f := osStr("pack", args, 0)
	i := 0
	st := newPackState()
	b := make([]byte, 0, 16)
	argi := 1 // index into args of the value for the current item
	for {
		c, ni, ok := packAdvance("pack", f, i, &st)
		i = ni
		if !ok {
			break
		}
		o := packItemOpt("pack", f, &i, c, &st)
		for pad := packPad(len(b), o.align); pad > 0; pad-- {
			b = append(b, 0)
		}
		switch o.code {
		case 'x':
			b = append(b, 0)
		case 'f', 'd', 'n':
			v := packFloatArg("pack", args, argi)
			bits := uint64(math.Float64bits(v))
			if o.size == 4 {
				bits = uint64(math.Float32bits(float32(v)))
			}
			b = packAppendUint(b, bits, o.size, st.little)
		case 's':
			s := osStr("pack", args, argi)
			if uint64(len(s)) >= uint64(1)<<(8*uint(o.size)) {
				ErrorString("string longer than given size")
			}
			b = packAppendUint(b, uint64(len(s)), o.size, st.little)
			b = append(b, s...)
		case 'z':
			s := osStr("pack", args, argi)
			if strings.IndexByte(s, 0) >= 0 {
				ErrorString("string contains zeros")
			}
			b = append(b, s...)
			b = append(b, 0)
		default: // integer items
			v := packIntArg("pack", args, argi)
			packCheckRange(v, o)
			b = packAppendUint(b, uint64(v), o.size, st.little)
		}
		argi++
	}
	return []Value{String(string(b))}
}

// strPacksize implements string.packsize: the exact size strPack produces.
func strPacksize(env *Env, args []Value) []Value {
	f := osStr("packsize", args, 0)
	i := 0
	st := newPackState()
	total := 0
	for {
		c, ni, ok := packAdvance("packsize", f, i, &st)
		i = ni
		if !ok {
			break
		}
		o := packItemOpt("packsize", f, &i, c, &st)
		if o.code == 's' || o.code == 'z' {
			ErrorString("variable-size format in string.packsize")
		}
		total += packPad(total, o.align) + o.size
	}
	return []Value{Int(int64(total))}
}

// strUnpack implements string.unpack: one value per item, then the position
// after the last one read.
func strUnpack(env *Env, args []Value) []Value {
	f := osStr("unpack", args, 0)
	s := osStr("unpack", args, 1)
	i := 0
	st := newPackState()
	// The start position follows posrelatI: zero means the beginning,
	// negatives count from the end, and everything clamps into [1, #s+1].
	pos := int64(1)
	if !Arg(args, 2).IsNil() {
		pos = osInt("unpack", args, 2)
	}
	switch {
	case pos > 0:
	case pos == 0:
		pos = 1
	case pos < int64(len(s)):
		pos += int64(len(s)) + 1
	default:
		pos = int64(len(s)) + 1
	}
	if pos > int64(len(s))+1 {
		pos = int64(len(s)) + 1
	}
	p := int(pos) - 1
	var out []Value
	for {
		c, ni, ok := packAdvance("unpack", f, i, &st)
		i = ni
		if !ok {
			break
		}
		o := packItemOpt("unpack", f, &i, c, &st)
		p += packPad(p, o.align)
		switch o.code {
		case 'x':
			packNeed(s, p, 1)
			p++
		case 'f', 'd', 'n':
			packNeed(s, p, o.size)
			bits := packReadUint(s, p, o.size, st.little)
			if o.size == 4 {
				out = append(out, Number(float64(math.Float32frombits(uint32(bits)))))
			} else {
				out = append(out, Number(math.Float64frombits(bits)))
			}
			p += o.size
		case 's':
			packNeed(s, p, o.size)
			n := packReadUint(s, p, o.size, st.little)
			p += o.size
			if n > uint64(len(s)-p) {
				ErrorString("data string too short")
			}
			out = append(out, unpackString(s, p, int(n)))
			p += int(n)
		case 'z':
			packNeed(s, p, 1)
			n := strings.IndexByte(s[p:], 0)
			if n < 0 {
				ErrorString("data string too short")
			}
			out = append(out, unpackString(s, p, n))
			p += n + 1
		default: // integer items
			packNeed(s, p, o.size)
			u := packReadUint(s, p, o.size, st.little)
			if o.signed && o.size < 8 && u&(uint64(1)<<(8*uint(o.size)-1)) != 0 {
				u |= ^uint64(0) << (8 * uint(o.size)) // sign-extend
			}
			out = append(out, Number(float64(int64(u))))
			p += o.size
		}
	}
	return append(out, Int(int64(p)+1))
}

func unpackString(packet string, start, size int) Value {
	field := packet[start : start+size]
	// Detach tiny fields so keeping one does not pin a large packet. Leave
	// small packets and fields that occupy a substantial fraction zero-copy.
	if len(packet) >= 64<<10 && size <= len(packet)/16 {
		field = strings.Clone(field)
	}
	return String(field)
}
