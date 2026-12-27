// Command webhook shows the consumer side of a signed webhook: the host acts
// as the provider -- it builds a payload, signs it with HMAC-SHA256 the way
// GitHub or Stripe would deliver one -- and main.lua verifies the signature
// with the crypto, hex and time libraries. Everything runs offline.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"path/filepath"
	"runtime"
	"time"

	"github.com/pulseaiclub/lug"
)

const secret = "whsec_9f8e7d6c"

func main() {
	// A delivery: the raw body and the signature a provider would put in a
	// header, plus the delivery time for a freshness check.
	payload := `{"event":"invoice.paid","amount":4200}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	signature := hex.EncodeToString(mac.Sum(nil))

	env := lug.New()
	env.Set("payload", lug.String(payload))
	env.Set("signature", lug.String(signature))
	env.Set("secret", lug.String(secret))
	env.Set("sent_at", lug.Int(time.Now().UnixMilli()))

	script, err := lug.CompileFile(exampleScript())
	if err != nil {
		log.Fatal(err)
	}
	if _, err := script.Run(env); err != nil {
		log.Fatal(err)
	}
}

// exampleScript sits next to this file, so the example runs from any directory.
func exampleScript() string {
	_, this, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(this), "main.lua")
}
