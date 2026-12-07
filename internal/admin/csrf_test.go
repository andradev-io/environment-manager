package admin

import "testing"

func TestGenerateToken(t *testing.T) {
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("expected 64-char hex token, got %d chars", len(token))
	}
	// Should be unique.
	token2, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken second: %v", err)
	}
	if token == token2 {
		t.Fatal("two tokens are identical")
	}
}

func TestValidateTokenMatch(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !ValidateToken(s, s.CSRFToken, s.CSRFToken) {
		t.Fatal("matching tokens rejected")
	}
}

func TestValidateTokenMismatch(t *testing.T) {
	sm := NewSessionManager()
	s, err := sm.Create()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ValidateToken(s, "wrong", s.CSRFToken) {
		t.Fatal("mismatched header accepted")
	}
	if ValidateToken(s, s.CSRFToken, "wrong") {
		t.Fatal("mismatched cookie accepted")
	}
}

func TestValidateTokenEmpty(t *testing.T) {
	sm := NewSessionManager()
	s, _ := sm.Create()
	if ValidateToken(s, "", s.CSRFToken) {
		t.Fatal("empty header accepted")
	}
	if ValidateToken(s, s.CSRFToken, "") {
		t.Fatal("empty cookie accepted")
	}
	if ValidateToken(nil, "a", "b") {
		t.Fatal("nil session accepted")
	}
}
