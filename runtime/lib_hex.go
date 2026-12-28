package runtime

import (
	"encoding/hex"
	"errors"
)

// installHex registers the "hex" library: lowercase hexadecimal encoding and
// case-insensitive decoding of binary strings.
func installHex(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "hex."+name)) }

	reg("encode", func(env *Env, args []Value) []Value {
		in := checkStr("hex.encode", args, 0)
		return []Value{String(hex.EncodeToString([]byte(in)))}
	})

	reg("decode", func(env *Env, args []Value) []Value {
		in := checkStr("hex.decode", args, 0)
		out, err := hex.DecodeString(in)
		if err != nil {
			var bad hex.InvalidByteError
			if errors.As(err, &bad) {
				Errorf("invalid hexadecimal character %q", string(rune(bad)))
			}
			ErrorString("odd-length hexadecimal string")
		}
		return []Value{String(string(out))}
	})

	e.Set("hex", TableVal(lib))
}
