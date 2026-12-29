package runtime

import (
	"strings"
	"testing"
)

// packWantStr asserts a byte-exact string result, printing both sides
// quoted so control bytes stay visible.
func packWantStr(t *testing.T, got Value, want string) {
	t.Helper()
	if !got.IsString() || got.Str() != want {
		t.Fatalf("got %q, want %q", got.Str(), want)
	}
}

// TestPackSize checks packsize arithmetic: alignment in native mode, none in
// explicit-endian modes, and the "!n" override.
func TestPackSize(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	for _, tc := range []struct {
		fmt  string
		want float64
	}{
		{"", 0}, {"<i4", 4}, {">i4", 4}, {"i4i4", 8}, // native mode aligns
		{"bi2", 4}, {"<bi2", 3}, {">bi2", 3}, // alignment only in native mode
		{"!1bi2", 3}, // "!1" disables alignment
		{"!4bi2", 4}, // i2 aligns to 2 under maxalign 4
		{"<x", 1}, {"<c4", 4}, {"B X I2", 4}, {"i3", 3}, {"<i8", 8}, {"<h", 2}, {"<d", 8},
		{"<f", 4}, {"<n", 8}, {"<j", 8}, {"<T", 8}, {"i8", 8},
	} {
		got := libStdCall(t, e, "string", "packsize", String(tc.fmt))
		libStdNum(t, got, tc.want)
	}
}

// TestPackSizeErrors covers variable-size formats and malformed options.
func TestPackSizeErrors(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	libStdErr(t, "variable-size format", func() { _ = libStdCall(t, e, "string", "packsize", String("<s1")) })
	libStdErr(t, "variable-size format", func() { _ = libStdCall(t, e, "string", "packsize", String("z")) })
	libStdErr(t, "unrecognized format option '%'", func() { _ = libStdCall(t, e, "string", "packsize", String("%")) })
	libStdErr(t, "integral size (9) out of limits [1,8]", func() { _ = libStdCall(t, e, "string", "packsize", String("i9")) })
	libStdErr(t, "integral size (1..8) expected", func() { _ = libStdCall(t, e, "string", "packsize", String("!3")) })
	libStdErr(t, "string size (9) out of limits [1,8]", func() { _ = libStdCall(t, e, "string", "packsize", String("<s9")) })
}

// TestPackUnpackBytes pins exact byte layouts.
func TestPackUnpackBytes(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	cases := []struct {
		fmt  string
		val  Value
		want string
	}{
		{"<I4", Int(42), "\x2a\x00\x00\x00"},
		{">I4", Int(42), "\x00\x00\x00\x2a"},
		{">i2", Int(-2), "\xff\xfe"},
		{"<i1", Int(-1), "\xff"},
		{"<B", Int(255), "\xff"},
		{"<b", Int(-128), "\x80"},
		{"<f", Number(3.5), "\x00\x00\x60\x40"},
		{">f", Number(3.5), "\x40\x60\x00\x00"},
		{">d", Number(1.0), "\x3f\xf0\x00\x00\x00\x00\x00\x00"},
		{"<x", Nil, "\x00"},
		{"<z", String("hi"), "hi\x00"},
		{"<s1", String("ab"), "\x02ab"},
		{"<b", String("3"), "\x03"}, // numbers coerce like Lua arguments
	}
	for _, tc := range cases {
		got := libStdCall(t, e, "string", "pack", String(tc.fmt), tc.val)
		if !got.IsString() || got.Str() != tc.want {
			t.Fatalf("pack(%q, %s) = %q, want %q", tc.fmt, ToString(tc.val), got.Str(), tc.want)
		}
	}
}

func TestPackPaddingAndFixedStrings(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	got := libStdCall(t, e, "string", "pack", String("xB"), Int(7))
	packWantStr(t, got, "\x00\x07")
	got = libStdCall(t, e, "string", "pack", String("<c4"), String("hi"))
	packWantStr(t, got, "hi\x00\x00")
	r := libStdCallN(t, e, "string", "unpack", String("<c4"), got)
	if len(r) != 2 {
		t.Fatalf("unpack(c4) returned %d values, want 2", len(r))
	}
	libStdStr(t, r[0], "hi\x00\x00")
	libStdNum(t, r[1], 5)
	got = libStdCall(t, e, "string", "pack", String("B X I2"), Int(1), Int(0x0203))
	packWantStr(t, got, "\x01\x00\x03\x02")
	libStdNum(t, libStdCall(t, e, "string", "packsize", String("B X I2")), 4)
}

// TestPackUnpackRoundTrip checks values survive pack+unpack, including the
// returned position.
func TestPackUnpackRoundTrip(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	type item struct {
		fmt string
		val float64
	}
	for _, tc := range []item{
		{"<I4", 42}, {">i8", -5}, {"<i2", -32768}, {"<i2", 32767},
		{"<f", 0.25}, {"<d", -12.75}, {"<n", 1.5}, {"<i1", -128}, {"<I8", 1000000},
	} {
		s := libStdCall(t, e, "string", "pack", String(tc.fmt), Number(tc.val))
		r := libStdCallN(t, e, "string", "unpack", String(tc.fmt), s)
		if len(r) != 2 {
			t.Fatalf("%s: unpack returned %d values, want 2", tc.fmt, len(r))
		}
		libStdNum(t, r[0], tc.val)
		libStdNum(t, r[1], float64(len(s.Str()))+1)
	}
}

// TestPackUnpackStrings covers s/z with position bookkeeping.
func TestPackUnpackStrings(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	s := libStdCall(t, e, "string", "pack", String("<s1s2"), String("ab"), String("cdefg"))
	packWantStr(t, s, "\x02ab\x05\x00cdefg") // the s2 length prefix is two bytes
	r := libStdCallN(t, e, "string", "unpack", String("<s1s2"), s)
	if len(r) != 3 {
		t.Fatalf("unpack returned %d values, want 3", len(r))
	}
	libStdStr(t, r[0], "ab")
	libStdStr(t, r[1], "cdefg")
	libStdNum(t, r[2], 11)

	r = libStdCallN(t, e, "string", "unpack", String("<z"), String("hi\x00tail"))
	if len(r) != 2 {
		t.Fatalf("unpack returned %d values, want 2", len(r))
	}
	libStdStr(t, r[0], "hi")
	libStdNum(t, r[1], 4)
}

// TestPackAlignment places an item after padding and reads it back.
func TestPackAlignment(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	s := libStdCall(t, e, "string", "pack", String("bi2"), Int(7), Int(258))
	packWantStr(t, s, "\x07\x00\x02\x01") // pad(1), then 258 little endian

	// Unpacking applies the same padding.
	r := libStdCallN(t, e, "string", "unpack", String("bi2"), s)
	libStdNum(t, r[0], 7)
	libStdNum(t, r[1], 258)
	libStdNum(t, r[2], 5)
}

// TestUnpackInit covers the start position and its clamping.
func TestUnpackInit(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	s := String("\x01\x02\x03\x04")
	libStdNum(t, libStdCall(t, e, "string", "unpack", String("<i2"), s, Int(3)), 0x0403)
	// Negative positions count from the end, oversized ones clamp to #s+1.
	r := libStdCallN(t, e, "string", "unpack", String("<i1"), s, Int(-1))
	libStdNum(t, r[0], 4)
	libStdNum(t, r[1], 5)
	if got := libStdCall(t, e, "string", "unpack", String(""), s, Int(99)); !got.IsNil() && got.Num() != 5 {
		t.Fatalf("unpack past the end = %s, want position 5", ToString(got))
	}
}

func TestUnpackNegativePositionClamps(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	r := libStdCallN(t, e, "string", "unpack", String("<B"), String("\x07"), Int(-99))
	if len(r) != 2 {
		t.Fatalf("unpack returned %d values, want 2", len(r))
	}
	libStdNum(t, r[0], 7)
	libStdNum(t, r[1], 2)
}

// TestPackErrors covers value and argument errors.
func TestPackErrors(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	libStdErr(t, "integer overflow", func() { _ = libStdCall(t, e, "string", "pack", String("i1"), Int(128)) })
	libStdErr(t, "integer overflow", func() { _ = libStdCall(t, e, "string", "pack", String("i1"), Int(-129)) })
	libStdErr(t, "integer overflow", func() { _ = libStdCall(t, e, "string", "pack", String("B"), Int(-1)) })
	libStdErr(t, "integer overflow", func() { _ = libStdCall(t, e, "string", "pack", String("i2"), Int(32768)) })
	libStdErr(t, "number has no integer representation", func() { _ = libStdCall(t, e, "string", "pack", String("i1"), Number(1.5)) })
	libStdErr(t, "number expected, got nil", func() { _ = libStdCall(t, e, "string", "pack", String("i1")) })
	libStdErr(t, "string longer than given size", func() {
		_ = libStdCall(t, e, "string", "pack", String("s1"), String(strings.Repeat("a", 256)))
	})
	libStdErr(t, "string contains zeros", func() { _ = libStdCall(t, e, "string", "pack", String("z"), String("a\x00b")) })
	libStdErr(t, "data string too short", func() { _ = libStdCall(t, e, "string", "unpack", String("<i4"), String("ab")) })
	libStdErr(t, "data string too short", func() { _ = libStdCall(t, e, "string", "unpack", String("<s1"), String("\xffab")) })
	libStdErr(t, "data string too short", func() { _ = libStdCall(t, e, "string", "unpack", String("z"), String("ab")) })
}

// TestPackNativeDefaults pins the default mode: native endianness with
// alignment on.
func TestPackNativeDefaults(t *testing.T) {
	e := NewWithLibraries(StringLibrary)
	// The host is little endian on every supported platform; compare against
	// the explicit mode instead of hardcoding bytes.
	native := libStdCall(t, e, "string", "pack", String("i4"), Int(1))
	little := libStdCall(t, e, "string", "pack", String("<i4"), Int(1))
	if !RawEqual(native, little) {
		t.Fatalf("default pack is not little endian on this host: %q vs %q", native.Str(), little.Str())
	}
}
