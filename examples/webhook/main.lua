-- Verifying a signed webhook with crypto, hex and time: the payload and its
-- HMAC-SHA256 signature arrive as strings, exactly what a provider delivers,
-- and nothing here touches the network.

-- Check the types of the values supplied by Go before using them.
local secret: string, payload: string = secret, payload
local signature: string, sent_at: number = signature, sent_at

-- 1. The check itself: HMAC-SHA256 over the raw body, compared against the
-- signature. Bodies are byte strings, so no encoding step is needed.
print("signature ok:", crypto.hmac_sha256(secret, payload) == signature)

-- 2. A tampered body fails: the digest moves with every byte. This is what
-- makes the signature a guarantee, not a label.
local tampered: string = payload:gsub("paid", "free")
print("tampered rejected:", crypto.hmac_sha256(secret, tampered) ~= signature)

-- 3. Digests and hex work together: some providers sign and send the raw
-- bytes, and hex renders them for comparison or storage.
print("hex round trip:", hex.encode(hex.decode(signature)) == signature)
print("digest size:", hex.decode(signature):len())  -- 32 bytes = SHA-256

-- 4. Freshness: reject deliveries older than a minute, however valid their
-- signature -- a replay carries a stale timestamp.
print("delivery fresh:", time.now_ms() - sent_at < 60 * 1000)

-- 5. With the signature verified, the payload is safe to act on.
local event: { event: string, amount: number } = json.decode(payload)
print("event:", event.event, event.amount)
