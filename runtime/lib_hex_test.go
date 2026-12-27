package runtime

import "testing"

func TestHexEncodeDecode(t *testing.T) {
	e := NewWithLibraries(installHex)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "hex", name, args...)
	}

	// Round-trip both directions, with binary bytes and the empty string.
	libStdStr(t, call("encode", String("abc")), "616263")
	libStdStr(t, call("encode", String("")), "")
	binary := "\x00\x01\xfe\xffHi \xf0\x9f\x8c\x9d"
	libStdStr(t, call("decode", call("encode", String(binary))), binary)
	libStdStr(t, call("encode", call("decode", String("0001FEff"))), "0001feff")

	// Decoding accepts upper, lower and mixed case.
	libStdStr(t, call("decode", String("aB1F")), "\xab\x1f")
	libStdStr(t, call("decode", String("ABCDEF")), "\xab\xcd\xef")
	libStdStr(t, call("decode", String("00")), "\x00")

	// Errors.
	libStdErr(t, "odd-length hexadecimal string", func() { call("decode", String("abc")) })
	libStdErr(t, `invalid hexadecimal character "z"`, func() { call("decode", String("ffzz")) })
	libStdErr(t, `invalid hexadecimal character "g"`, func() { call("decode", String("gg")) })
	libStdErr(t, "bad argument #1 to 'hex.encode' (string expected, got nil)",
		func() { call("encode") })
}
