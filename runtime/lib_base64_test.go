package runtime

import "testing"

func TestBase64Lib(t *testing.T) {
	e := libStdEnv(t)
	call := func(name string, in string) Value {
		t.Helper()
		return libStdCall(t, e, "base64", name, String(in))
	}

	libStdStr(t, call("encode", "hello"), "aGVsbG8=")
	libStdStr(t, call("decode", "aGVsbG8="), "hello")
	// Padding is optional on input, and line wraps are ignored, since base64
	// blobs often arrive wrapped (PEM, MIME).
	libStdStr(t, call("decode", "aGVsbG8"), "hello")
	libStdStr(t, call("decode", "aGVs\nbG8="), "hello")
	libStdStr(t, call("decode", "aGVsbG8=\r\n"), "hello")

	// Arbitrary bytes survive a round trip.
	binary := string([]byte{0x00, 0xff, 0x10, 0x7f})
	libStdStr(t, call("decode", call("encode", binary).Str()), binary)

	// The URL-safe alphabet is unpadded and on input takes padding too.
	libStdStr(t, call("url_encode", "\xfb\xff"), "-_8")
	libStdStr(t, call("url_decode", "-_8"), "\xfb\xff")
	libStdStr(t, call("url_decode", "-_8="), "\xfb\xff")
	libStdStr(t, call("url_encode", "a?b/c"), "YT9iL2M")

	libStdErr(t, "base64.decode: illegal base64 data", func() { call("decode", "!!!") })
	libStdErr(t, "base64.decode: illegal base64 data", func() { call("decode", "-_8") })
	libStdErr(t, "base64.url_decode", func() { call("url_decode", "a+b/") })
	libStdErr(t, "bad argument #1 to 'base64.encode' (string expected, got table)", func() {
		libStdCall(t, e, "base64", "encode", TableVal(NewTable()))
	})
}
