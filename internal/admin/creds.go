// Package admin implements authentication infrastructure for the envmgr admin panel:
// credential storage (argon2id password hashing, TOTP secrets, recovery codes),
// session management, CSRF tokens, login lockout, and terminal QR rendering.
package admin

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const credsFile = "admin-creds.json"

// DefaultUsername is the admin username of a creds file made before phase G
// (no username field) and the default answer of admin init.
const DefaultUsername = "admin"

// AccountKey is the fixed key of the one admin account in LoginLimiter: the
// lockout and the TOTP step belong to the account, never to the username
// typed at login.
const AccountKey = "account"

// usernameRuleText is the fixed text of the username rule.
const usernameRuleText = "username must be 1-32 characters: a lower-case letter, then lower-case letters, digits, '.', '_' or '-'"

// Password length limits, in bytes.
const (
	minPasswordLen = 12
	maxPasswordLen = 1024
)

// ValidateUsername holds the username rule: 1 to 32 bytes, a lower-case
// ASCII letter first, then lower-case letters, digits, '.', '_' or '-'
// (^[a-z][a-z0-9._-]{0,31}$). No ':' (never an audit actor "token:<name>")
// and no upper case (the login compares it exactly).
func ValidateUsername(s string) error {
	if len(s) < 1 || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return errors.New(usernameRuleText)
	}
	for i := 1; i < len(s); i++ {
		if !usernameByte(s[i]) {
			return errors.New(usernameRuleText)
		}
	}
	return nil
}

func usernameByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
}

// ValidatePassword holds the admin password rule shared by admin init and
// the first-run setup: at least 12 and at most 1024 bytes.
func ValidatePassword(password string) error {
	if len(password) < minPasswordLen {
		return errors.New("password must be at least 12 characters")
	}
	if len(password) > maxPasswordLen {
		return errors.New("password must be at most 1024 characters")
	}
	return nil
}

// ErrCredsNotExist means admin-creds.json has not been created yet.
var ErrCredsNotExist = errors.New("admin credentials do not exist (run 'envmgr parent admin init')")

// ErrAdminExists means CreateCreds found admin-creds.json already present:
// exactly one admin exists, and the first-run setup or admin init that lost
// the race writes nothing.
var ErrAdminExists = errors.New("admin credentials already exist")

// ErrCredsBusy means the creds lock (admin-creds.lock) was not free in time.
var ErrCredsBusy = errors.New("the admin credentials are being written by another envmgr")

// AdminCreds holds the admin panel authentication state written to disk.
type AdminCreds struct {
	// Username is the one admin account's name (phase G); "" in files older
	// than G, which LoadCreds reads as DefaultUsername.
	Username string `json:"username,omitempty"`
	// AdminID identifies the admin these creds belong to (32 hex
	// characters). Every login session and API token carries the id of the
	// creds it was made under, and the hub refuses any whose id differs from
	// the current file's, so a new admin never revives an earlier one's.
	AdminID       string    `json:"adminId"`
	PasswordHash  string    `json:"passwordHash"`
	TOTPSecret    string    `json:"totpSecret"`
	RecoveryCodes []string  `json:"recoveryCodes"`
	CreatedAt     time.Time `json:"createdAt"`
}

// Argon2id parameters per the Phase B plan.
const (
	argon2Time    = 3
	argon2Memory  = 65536 // KB
	argon2Threads = 4
	argon2SaltLen = 16
	argon2KeyLen  = 32
)

// InitCreds generates admin credentials for username and writes them
// atomically to <dir>/admin-creds.json with mode 0600. The password is hashed
// with argon2id, a TOTP secret is generated, and 10 recovery codes are created
// and stored as bcrypt hashes. It returns the plaintext recovery codes and the
// creds written, so the caller needs no reload for the QR code.
func InitCreds(dir, username, password string) ([]string, *AdminCreds, error) {
	creds, codes, err := newCreds(username, password)
	if err != nil {
		return nil, nil, err
	}
	if err := writeCredsAtomic(dir, creds); err != nil {
		return nil, nil, err
	}
	return codes, creds, nil
}

// ReinitCreds is InitCreds for admin init --force: it replaces the existing
// file through ReplaceCreds, with a new admin id unless keepAdminID.
//
// C0 contract: the admin id handling is wp-auth's; this body only builds the
// creds and replaces the file.
func ReinitCreds(dir, username, password string, keepAdminID bool) ([]string, *AdminCreds, error) {
	_ = keepAdminID
	creds, codes, err := newCreds(username, password)
	if err != nil {
		return nil, nil, err
	}
	if err := ReplaceCreds(dir, creds); err != nil {
		return nil, nil, err
	}
	return codes, creds, nil
}

// newCreds builds the creds of a new admin and returns them with the
// plaintext recovery codes.
func newCreds(username, password string) (*AdminCreds, []string, error) {
	if err := ValidateUsername(username); err != nil {
		return nil, nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, nil, fmt.Errorf("hashing password: %w", err)
	}
	secret, err := GenerateSecret()
	if err != nil {
		return nil, nil, fmt.Errorf("generating TOTP secret: %w", err)
	}
	codes, codeHashes, err := GenerateRecoveryCodes(10)
	if err != nil {
		return nil, nil, fmt.Errorf("generating recovery codes: %w", err)
	}
	creds := &AdminCreds{
		Username:      username,
		PasswordHash:  hash,
		TOTPSecret:    secret,
		RecoveryCodes: codeHashes,
		CreatedAt:     time.Now().UTC(),
	}
	return creds, codes, nil
}

// CreateCreds writes c as the first admin: it never replaces an existing
// admin-creds.json and answers ErrAdminExists when one is present, or
// ErrCredsBusy when the creds lock is not free in time.
//
// C0 contract: the lock, the random temp name and the no-replace os.Link
// publish are wp-auth's; this body checks presence and writes atomically.
func CreateCreds(dir string, c *AdminCreds) error {
	if CredsPresent(dir) {
		return ErrAdminExists
	}
	return writeCredsAtomic(dir, c)
}

// ReplaceCreds writes c over the existing admin-creds.json (admin init
// --force only), under the creds lock.
//
// C0 contract: the lock and the Windows rename retry are wp-auth's.
func ReplaceCreds(dir string, c *AdminCreds) error {
	return writeCredsAtomic(dir, c)
}

// CredsPresent reports whether an admin exists: true unless os.Lstat of
// <dir>/admin-creds.json answers fs.ErrNotExist. A permission or I/O error,
// a directory, a link, an empty or a corrupt file all count as present, so a
// broken file never reopens the first-run setup (fail closed).
func CredsPresent(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, credsFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// LoadCreds reads and parses admin-creds.json from dir. Returns
// ErrCredsNotExist when the file is missing.
func LoadCreds(dir string) (*AdminCreds, error) {
	p := filepath.Join(dir, credsFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrCredsNotExist
	}
	if err != nil {
		return nil, err
	}
	var c AdminCreds
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", credsFile, err)
	}
	return &c, nil
}

// CredsExist reports whether admin-creds.json exists in dir.
func CredsExist(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, credsFile))
	return err == nil
}

// ConsumeRecoveryCode scans the stored bcrypt hashes in constant time, removes
// the matching entry if found, rewrites the file atomically, and returns true.
// Returns false when no code matches. The code is accepted with or without the
// dashes and spaces of the printed form (FormatRecoveryCode), in any case.
func ConsumeRecoveryCode(dir, code string) (bool, error) {
	// The stored hashes are of the bare lowercase code.
	code = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(code))
	c, err := LoadCreds(dir)
	if err != nil {
		return false, err
	}
	idx := -1
	for i, h := range c.RecoveryCodes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(code)) == nil {
			idx = i
		}
	}
	if idx < 0 {
		return false, nil
	}
	c.RecoveryCodes = append(c.RecoveryCodes[:idx], c.RecoveryCodes[idx+1:]...)
	if err := writeCredsAtomic(dir, c); err != nil {
		return false, err
	}
	return true, nil
}

// ScanRecoveryCodes compares code with every stored recovery-code hash of
// creds without an early exit, consuming and writing nothing. A login runs
// it for every request that carries a recovery code and fails before the
// second factor, so a wrong username or password costs the same bcrypt work
// as a wrong code.
//
// C0 contract: the scan is wp-auth's; the stub answers false.
func ScanRecoveryCodes(creds *AdminCreds, code string) bool {
	_, _ = creds, code
	return false
}

// VerifyPassword checks a plaintext password against the stored argon2id PHC hash.
func VerifyPassword(hash, password string) (bool, error) {
	salt, stored, params, err := parsePHC(hash)
	if err != nil {
		return false, err
	}
	derived := argon2.IDKey([]byte(password), salt, params.time, params.memory, uint8(params.threads), params.keyLen)
	return subtle.ConstantTimeCompare(stored, derived) == 1, nil
}

// HashPassword hashes password with argon2id and returns the PHC string.
func HashPassword(password string) (string, error) {
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argon2Memory, argon2Time, argon2Threads,
		hex.EncodeToString(salt), hex.EncodeToString(key)), nil
}

type phcParams struct {
	time, memory, threads, keyLen uint32
}

// parsePHC parses $argon2id$v=19$m=65536,t=3,p=4$<hex-salt>$<hex-key>.
func parsePHC(hash string) (salt, key []byte, p phcParams, err error) {
	parts := strings.Split(hash, "$")
	// Split on "$" gives: ["","argon2id","v=19","m=65536,t=3,p=4","hexsalt","hexkey"]
	if len(parts) != 6 || parts[1] != "argon2id" {
		return nil, nil, p, errors.New("invalid argon2id PHC hash format")
	}
	paramStr := parts[3]
	for _, kv := range strings.Split(paramStr, ",") {
		switch {
		case strings.HasPrefix(kv, "m="):
			fmt.Sscanf(kv[2:], "%d", &p.memory)
		case strings.HasPrefix(kv, "t="):
			fmt.Sscanf(kv[2:], "%d", &p.time)
		case strings.HasPrefix(kv, "p="):
			fmt.Sscanf(kv[2:], "%d", &p.threads)
		}
	}
	p.keyLen = argon2KeyLen
	salt, err = hex.DecodeString(parts[4])
	if err != nil {
		return nil, nil, p, fmt.Errorf("decoding salt: %w", err)
	}
	key, err = hex.DecodeString(parts[5])
	if err != nil {
		return nil, nil, p, fmt.Errorf("decoding key: %w", err)
	}
	return salt, key, p, nil
}

// GenerateRecoveryCodes makes n recovery codes: the plaintexts are the 16
// unformatted characters, the hashes their bcrypt hashes.
func GenerateRecoveryCodes(n int) (plaintexts, hashes []string, err error) {
	const charset = "abcdefghjkmnpqrstuvwxyz23456789" // no ambiguous chars
	for i := 0; i < n; i++ {
		code := make([]byte, 16)
		for j := range code {
			b := make([]byte, 1)
			// Rejection sampling keeps the draw uniform: 240 is the largest
			// multiple of len(charset) (30) in a byte, so plain modulo would
			// favour the first 16 alphabet characters.
			for {
				if _, err := rand.Read(b); err != nil {
					return nil, nil, err
				}
				if b[0] < byte(256/len(charset)*len(charset)) {
					break
				}
			}
			code[j] = charset[int(b[0])%len(charset)]
		}
		plain := string(code)
		hash, err := bcrypt.GenerateFromPassword([]byte(plain), 10)
		if err != nil {
			return nil, nil, err
		}
		plaintexts = append(plaintexts, plain)
		hashes = append(hashes, string(hash))
	}
	return plaintexts, hashes, nil
}

// FormatRecoveryCode formats a 16-char code as abcd-efgh-ijkl-mnop.
func FormatRecoveryCode(code string) string {
	if len(code) != 16 {
		return code
	}
	return code[0:4] + "-" + code[4:8] + "-" + code[8:12] + "-" + code[12:16]
}

func writeCredsAtomic(dir string, creds *AdminCreds) error {
	b, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	// On a new machine the hub has never run, so its folder is not there yet.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(dir, credsFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
