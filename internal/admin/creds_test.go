package admin

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestInitAndLoadCreds(t *testing.T) {
	dir := t.TempDir()
	codes, _, err := InitCreds(dir, DefaultUsername, "testpassword123")
	if err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	if len(codes) != 10 {
		t.Fatalf("expected 10 recovery codes, got %d", len(codes))
	}

	creds, err := LoadCreds(dir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
	if creds.TOTPSecret == "" {
		t.Fatal("TOTP secret is empty")
	}
	if len(creds.RecoveryCodes) != 10 {
		t.Fatalf("expected 10 recovery code hashes, got %d", len(creds.RecoveryCodes))
	}
	if creds.PasswordHash == "" {
		t.Fatal("password hash is empty")
	}

	// Verify file permissions.
	info, err := os.Stat(filepath.Join(dir, credsFile))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	// Windows has no POSIX permission bits: Stat reports 0666 for a normal
	// file regardless of the mode passed to WriteFile, so the 0600 contract
	// of admin-creds.json is asserted on Unix only.
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("expected mode 0600, got %o", perm)
		}
	}
}

func TestLoadCredsNotExist(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadCreds(dir)
	if err != ErrCredsNotExist {
		t.Fatalf("expected ErrCredsNotExist, got %v", err)
	}
}

func TestVerifyPassword(t *testing.T) {
	dir := t.TempDir()
	password := "correcthorsebatterystaple"
	if _, _, err := InitCreds(dir, DefaultUsername, password); err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	creds, err := LoadCreds(dir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}

	ok, err := VerifyPassword(creds.PasswordHash, password)
	if err != nil {
		t.Fatalf("VerifyPassword: %v", err)
	}
	if !ok {
		t.Fatal("correct password rejected")
	}

	ok, err = VerifyPassword(creds.PasswordHash, "wrongpassword1234")
	if err != nil {
		t.Fatalf("VerifyPassword wrong: %v", err)
	}
	if ok {
		t.Fatal("wrong password accepted")
	}
}

func TestConsumeRecoveryCode(t *testing.T) {
	dir := t.TempDir()
	codes, _, err := InitCreds(dir, DefaultUsername, "testpassword123")
	if err != nil {
		t.Fatalf("InitCreds: %v", err)
	}

	// Consume first code.
	consumed, err := ConsumeRecoveryCode(dir, codes[0])
	if err != nil {
		t.Fatalf("ConsumeRecoveryCode: %v", err)
	}
	if !consumed {
		t.Fatal("valid code not consumed")
	}

	// Same code again should fail.
	consumed, err = ConsumeRecoveryCode(dir, codes[0])
	if err != nil {
		t.Fatalf("ConsumeRecoveryCode second: %v", err)
	}
	if consumed {
		t.Fatal("already-consumed code accepted")
	}

	// Wrong code should fail.
	consumed, err = ConsumeRecoveryCode(dir, "zzzzzzzzzzzzzzzz")
	if err != nil {
		t.Fatalf("ConsumeRecoveryCode wrong: %v", err)
	}
	if consumed {
		t.Fatal("invalid code consumed")
	}

	// Verify count decreased.
	creds, err := LoadCreds(dir)
	if err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
	if len(creds.RecoveryCodes) != 9 {
		t.Fatalf("expected 9 remaining codes, got %d", len(creds.RecoveryCodes))
	}
}

func TestCredsPresentAfterInit(t *testing.T) {
	dir := t.TempDir()
	if CredsPresent(dir) {
		t.Fatal("CredsPresent true on empty dir")
	}
	if _, _, err := InitCreds(dir, DefaultUsername, "testpassword123"); err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	if !CredsPresent(dir) {
		t.Fatal("CredsPresent false after init")
	}
}

func TestFormatRecoveryCode(t *testing.T) {
	got := FormatRecoveryCode("abcdefghijklmnop")
	want := "abcd-efgh-ijkl-mnop"
	if got != want {
		t.Fatalf("FormatRecoveryCode: got %q, want %q", got, want)
	}
}
