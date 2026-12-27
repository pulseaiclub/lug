# webhook verification example

`main.go` plays the provider: it builds a JSON payload, signs it with
HMAC-SHA256 (the scheme GitHub and Stripe deliver), and hands the payload,
signature, secret and delivery time to `main.lua` as ordinary globals. The
script then does what a webhook consumer does, entirely offline.

The script covers the verification checklist:

- `crypto.hmac_sha256` — the signature check over the raw body
- tamper rejection — one changed byte moves the digest
- `hex` — digest round trips and the 32-byte size check
- `time.now_ms` — a freshness window that defeats replays
- `json.decode` — acting on the verified payload

Run it from the repository root:

```sh
go run ./examples/webhook
```
