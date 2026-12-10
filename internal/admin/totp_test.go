package admin

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestGenerateSecret(t *testing.T) {
	s, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret: %v", err)
	}
	if len(s) == 0 {
		t.Fatal("empty secret")
	}
	_, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(s))
	if err != nil {
		t.Fatalf("generated secret not valid base32: %v", err)
	}
}

func TestVerifyCodeValid(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret: %v", err)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	now := time.Now().Unix() / totpPeriod
	code := generateTOTP(key, now)

	step, err := VerifyCode(secret, code)
	if err != nil {
		t.Fatalf("VerifyCode: %v", err)
	}
	if step != now {
		t.Fatalf("expected step %d, got %d", now, step)
	}
}

func TestVerifyCodeAdjacentStep(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret: %v", err)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	now := time.Now().Unix() / totpPeriod
	code := generateTOTP(key, now-1)

	step, err := VerifyCode(secret, code)
	if err != nil {
		t.Fatalf("VerifyCode adjacent: %v", err)
	}
	if step != now-1 {
		t.Fatalf("expected step %d, got %d", now-1, step)
	}
}

func TestVerifyCodeInvalid(t *testing.T) {
	secret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret: %v", err)
	}
	_, err = VerifyCode(secret, "000000")
	if err == nil {
		t.Fatal("expected error for invalid code")
	}
}

func TestVerifyCodeWrongLength(t *testing.T) {
	_, err := VerifyCode("JBSWY3DPEHPK3PXP", "12345")
	if err == nil {
		t.Fatal("expected error for wrong length")
	}
}

func TestGenerateQRURI(t *testing.T) {
	uri := GenerateQRURI("envmgr:myhost", "JBSWY3DPEHPK3PXP")
	if uri == "" {
		t.Fatal("empty URI")
	}
	for _, want := range []string{"otpauth://totp/envmgr:myhost", "secret=JBSWY3DPEHPK3PXP", "issuer=envmgr", "algorithm=SHA1", "digits=6", "period=30"} {
		if !strings.Contains(uri, want) {
			t.Fatalf("URI missing %q: %s", want, uri)
		}
	}
}
