// Package webhooks implements outgoing, signed webhook deliveries for the
// admin panel phase D (design note sections 4-5). It is a leaf package:
// internal/remote, internal/web and later the CLI import it, so it must not
// import any of them. Storage lives under the parent dir (ENVMGR_HOME/parent)
// as subscriptions.json (0600, atomic) and deliveries.jsonl (0600,
// append-only with rotation). Payloads carry ids and names only, never
// values and never secret references.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader is the HTTP header carrying the delivery signature.
const SignatureHeader = "X-Envmgr-Signature"

// StaleWindow is the recommended receiver replay window: a delivery whose
// timestamp differs from the receiver's clock by more than this is stale.
const StaleWindow = 5 * time.Minute

// SignPayload returns the value for SignatureHeader over body with secret:
// "t=<unix>,v1=<hex HMAC-SHA256>", where the HMAC input is "<t>." + body.
func SignPayload(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", ts)
	mac.Write(body)
	return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// VerifySignature parses a SignatureHeader value produced by SignPayload and
// checks the HMAC and the freshness of t against now. It returns a distinct
// error for a stale timestamp so receivers can tell replay from tampering.
func VerifySignature(secret, header string, body []byte, now time.Time) error {
	var t int64
	var sig string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return fmt.Errorf("malformed signature header")
		}
		switch k {
		case "t":
			// The whole value must be the number: the HMAC covers it as sent.
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return fmt.Errorf("malformed signature timestamp")
			}
			t = n
		case "v1":
			sig = v
		}
	}
	if sig == "" || t == 0 {
		return fmt.Errorf("malformed signature header")
	}
	diff := now.Sub(time.Unix(t, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > StaleWindow {
		return fmt.Errorf("signature timestamp is stale (older than %s)", StaleWindow)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", t)
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}
