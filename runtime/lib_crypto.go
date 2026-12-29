package runtime

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"math"
)

// installCrypto registers the "crypto" library: common digests and HMACs as
// lowercase hex strings, plus secure random bytes for tokens and keys.
func installCrypto(e *Env) {
	lib := NewTable()
	reg := func(name string, fn Fn) { lib.Set(String(name), NewClosure(fn, "crypto."+name)) }

	digest := func(hash func() hash.Hash, name string) {
		reg(name, func(env *Env, args []Value) []Value {
			in := checkStr("crypto."+name, args, 0)
			h := hash()
			h.Write([]byte(in))
			return []Value{String(hex.EncodeToString(h.Sum(nil)))}
		})
	}
	mac := func(hash func() hash.Hash, name string) {
		reg(name, func(env *Env, args []Value) []Value {
			key := []byte(checkStr("crypto."+name, args, 0))
			msg := []byte(checkStr("crypto."+name, args, 1))
			h := hmac.New(hash, key)
			h.Write(msg)
			return []Value{String(hex.EncodeToString(h.Sum(nil)))}
		})
	}

	digest(md5.New, "md5")
	digest(sha1.New, "sha1")
	digest(sha256.New, "sha256")
	mac(md5.New, "hmac_md5")
	mac(sha1.New, "hmac_sha1")
	mac(sha256.New, "hmac_sha256")

	reg("random_bytes", func(env *Env, args []Value) []Value {
		n := checkNum("random_bytes", args, 0)
		if n != math.Trunc(n) || n < 1 || n > 1<<20 {
			Errorf("bad argument #1 to 'random_bytes' (size out of range)")
		}
		buf := make([]byte, int(n))
		if _, err := rand.Read(buf); err != nil {
			Errorf("crypto.random_bytes: %v", err)
		}
		return []Value{String(string(buf))}
	})

	e.Set("crypto", TableVal(lib))
}
