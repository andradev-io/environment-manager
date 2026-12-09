package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpPeriod    = 30
	totpDigits    = 6
	totpSecretLen = 20
)

// GenerateSecret produces a 20-byte random TOTP secret, base32-encoded without padding.
func GenerateSecret() (string, error) {
	b := make([]byte, totpSecretLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b), nil
}

// VerifyCode checks a 6-digit TOTP code against the base32 secret using RFC 6238
// HMAC-SHA1 with a 30-second period. It accepts the current step and one adjacent
// step (previous or next) to tolerate clock skew. Returns the matched step index
// for replay prevention, or an error when the code is invalid or malformed.
func VerifyCode(secret, code string) (matchedStep int64, err error) {
	return VerifyCodeAt(secret, code, time.Now())
}

// VerifyCodeAt is VerifyCode at the time at instead of now: it accepts the
// step of at and the steps next to it.
func VerifyCodeAt(secret, code string, at time.Time) (matchedStep int64, err error) {
	if len(code) != totpDigits {
		return 0, errors.New("invalid TOTP code length")
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		return 0, fmt.Errorf("decoding TOTP secret: %w", err)
	}
	now := at.Unix() / totpPeriod
	for _, offset := range []int64{-1, 0, 1} {
		step := now + offset
		generated := generateTOTP(key, step)
		if generated == code {
			return step, nil
		}
	}
	return 0, errors.New("invalid TOTP code")
}

// GenerateQRURI builds an otpauth:// URI for QR code display.
func GenerateQRURI(hostname, secret string) string {
	u := url.URL{
		Scheme: "otpauth",
		Host:   "totp",
		Path:   "/envmgr:" + hostname,
	}
	q := u.Query()
	q.Set("secret", secret)
	q.Set("issuer", "envmgr")
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprintf("%d", totpDigits))
	q.Set("period", fmt.Sprintf("%d", totpPeriod))
	u.RawQuery = q.Encode()
	return u.String()
}

func generateTOTP(key []byte, step int64) string {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(buf)
	hash := mac.Sum(nil)
	offset := hash[len(hash)-1] & 0x0f
	truncated := binary.BigEndian.Uint32(hash[offset:offset+4]) & 0x7fffffff
	code := truncated % 1000000
	return fmt.Sprintf("%06d", code)
}
