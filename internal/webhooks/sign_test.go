package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

// TestSignAndVerify (group 7) pins the header format and round trip; a stale
// t is flagged distinctly.
func TestSignAndVerify(t *testing.T) {
	secret := "s3cr3t"
	ts := int64(1760000000)
	body := []byte(`{"event":"machine.online"}`)
	hdr := SignPayload(secret, ts, body)
	if !strings.HasPrefix(hdr, "t=1760000000,v1=") {
		t.Fatalf("header format: %q", hdr)
	}
	// The contract, computed here the way a receiver would: HMAC-SHA256 with
	// the secret as key over t + "." + the raw body, in hex.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(`1760000000.{"event":"machine.online"}`))
	if want := "t=1760000000,v1=" + hex.EncodeToString(mac.Sum(nil)); hdr != want {
		t.Fatalf("signature:\n got %s\nwant %s", hdr, want)
	}
	if err := VerifySignature(secret, hdr, body, time.Unix(ts, 0)); err != nil {
		t.Fatalf("verify fresh: %v", err)
	}
	if err := VerifySignature("wrong", hdr, body, time.Unix(ts, 0)); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("wrong secret: %v", err)
	}
	stale := time.Unix(ts, 0).Add(StaleWindow + time.Minute)
	if err := VerifySignature(secret, hdr, body, stale); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale t not flagged: %v", err)
	}
	early := time.Unix(ts, 0).Add(-StaleWindow - time.Minute)
	if err := VerifySignature(secret, hdr, body, early); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("t from the future not flagged: %v", err)
	}
	tampered := []byte(`{"event":"machine.offline"}`)
	if err := VerifySignature(secret, hdr, tampered, time.Unix(ts, 0)); err == nil {
		t.Fatal("tampered body accepted")
	}
	for _, bad := range []string{"", "t=1760000000", "v1=abcd", "garbage", "t=x,v1=abcd"} {
		if err := VerifySignature(secret, bad, body, time.Unix(ts, 0)); err == nil {
			t.Errorf("malformed header %q accepted", bad)
		}
	}
}
