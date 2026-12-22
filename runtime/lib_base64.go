package runtime

import (
	"encoding/base64"
	"strings"
)

func init() { installers = append(installers, installBase64) }

// installBase64 registers the "base64" library: the standard padded alphabet
// (encode/decode) and the URL-safe unpadded one (url_encode/url_decode), the
// pair used in data URLs, JWTs and query parameters.
func installBase64(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "base64."+name)) }

	reg("encode", func(env *Env, args []Value) []Value {
		in := osStr("base64.encode", args, 0)
		return []Value{String(base64.StdEncoding.EncodeToString([]byte(in)))}
	})

	reg("decode", func(env *Env, args []Value) []Value {
		in := stripASCIIWhitespace(osStr("base64.decode", args, 0))
		// Unpadded input is common; the padding carries no information.
		out, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(in, "="))
		if err != nil {
			Errorf("base64.decode: %v", err)
		}
		return []Value{String(string(out))}
	})

	reg("url_encode", func(env *Env, args []Value) []Value {
		in := osStr("base64.url_encode", args, 0)
		return []Value{String(base64.RawURLEncoding.EncodeToString([]byte(in)))}
	})

	reg("url_decode", func(env *Env, args []Value) []Value {
		in := stripASCIIWhitespace(osStr("base64.url_decode", args, 0))
		out, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(in, "="))
		if err != nil {
			Errorf("base64.url_decode: %v", err)
		}
		return []Value{String(string(out))}
	})

	e.Set("base64", TableVal(lib))
}

// stripASCIIWhitespace removes line breaks and spaces from base64 text, since
// encoded blobs often arrive wrapped (PEM, MIME) and whitespace carries no
// payload.
func stripASCIIWhitespace(s string) string {
	if !strings.ContainsAny(s, " \t\r\n") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
