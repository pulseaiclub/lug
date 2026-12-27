package runtime

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"hash"
	"strings"
	"testing"
)

// cryptoHmacGo is the Go-side HMAC hex for a key/msg pair, used to check the
// library against the standard library's own implementation.
func cryptoHmacGo(newHash func() hash.Hash, key, msg string) string {
	h := hmac.New(newHash, []byte(key))
	h.Write([]byte(msg))
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestCryptoDigests(t *testing.T) {
	e := NewWithLibraries(installCrypto)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "crypto", name, args...)
	}

	// Known vectors.
	libStdStr(t, call("sha256", String("abc")),
		"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")
	libStdStr(t, call("sha256", String("")),
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
	libStdStr(t, call("sha1", String("abc")), "a9993e364706816aba3e25717850c26c9cd0d89d")
	libStdStr(t, call("md5", String("abc")), "900150983cd24fb0d6963f7d28e17f72")
	libStdStr(t, call("md5", String("")), "d41d8cd98f00b204e9800998ecf8427e")

	// Numbers coerce to strings, like Lua's string side of checkstring.
	libStdStr(t, call("sha1", Int(1)), fmt.Sprintf("%x", sha1.Sum([]byte("1"))))
	libStdStr(t, call("md5", Number(2.5)), fmt.Sprintf("%x", md5.Sum([]byte("2.5"))))

	libStdErr(t, "bad argument #1 to 'crypto.sha256' (string expected, got table)",
		func() { call("sha256", TableVal(NewTable())) })
}

func TestCryptoHmac(t *testing.T) {
	e := NewWithLibraries(installCrypto)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "crypto", name, args...)
	}

	// RFC 4231 test case 1.
	key := strings.Repeat("\x0b", 20)
	libStdStr(t, call("hmac_sha256", String(key), String("Hi There")),
		"b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7")

	// Agreement with Go's own HMAC for one other key/msg pair per variant.
	libStdStr(t, call("hmac_sha256", String("key"), String("some message")),
		cryptoHmacGo(sha256.New, "key", "some message"))
	libStdStr(t, call("hmac_sha1", String("key"), String("some message")),
		cryptoHmacGo(sha1.New, "key", "some message"))
	libStdStr(t, call("hmac_md5", String("key"), String("some message")),
		cryptoHmacGo(md5.New, "key", "some message"))
}

func TestCryptoRandomBytes(t *testing.T) {
	e := NewWithLibraries(installCrypto)
	call := func(name string, args ...Value) Value {
		return libStdCall(t, e, "crypto", name, args...)
	}

	one := call("random_bytes", Int(1))
	if !one.IsString() || len(one.Str()) != 1 {
		t.Fatalf("random_bytes(1) = %s, want a 1-byte string", ToString(one))
	}
	chunk := call("random_bytes", Int(64))
	if !chunk.IsString() || len(chunk.Str()) != 64 {
		t.Fatalf("random_bytes(64) = %s, want a 64-byte string", ToString(chunk))
	}
	again := call("random_bytes", Int(64))
	if !again.IsString() || again.Str() == chunk.Str() {
		t.Fatal("two random_bytes(64) calls returned the same bytes")
	}

	libStdErr(t, "bad argument #1 to 'random_bytes' (size out of range)", func() { call("random_bytes", Int(0)) })
	libStdErr(t, "bad argument #1 to 'random_bytes' (size out of range)", func() { call("random_bytes", Int(1<<20+1)) })
	libStdErr(t, "bad argument #1 to 'random_bytes' (size out of range)", func() { call("random_bytes", Number(1.5)) })
	libStdErr(t, "bad argument #1 to 'random_bytes' (number expected, got string)",
		func() { call("random_bytes", String("x")) })
}
