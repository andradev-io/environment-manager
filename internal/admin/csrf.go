package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
)

// GenerateToken produces a 32-byte random CSRF token, hex-encoded (64 chars).
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ValidateToken checks that both the header and cookie tokens match the
// session's stored CSRF token using constant-time comparison. Returns false
// when either is empty or mismatched.
func ValidateToken(session *Session, headerToken, cookieToken string) bool {
	if session == nil || headerToken == "" || cookieToken == "" {
		return false
	}
	stored := []byte(session.CSRFToken)
	h := []byte(headerToken)
	c := []byte(cookieToken)
	return subtle.ConstantTimeCompare(stored, h) == 1 &&
		subtle.ConstantTimeCompare(stored, c) == 1
}
