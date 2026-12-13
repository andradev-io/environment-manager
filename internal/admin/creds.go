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
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const credsFile = "admin-creds.json"

// ErrCredsNotExist means admin-creds.json has not been created yet.
var ErrCredsNotExist = errors.New("admin credentials do not exist (run 'envmgr parent admin init')")

// AdminCreds holds the admin panel authentication state written to disk.
type AdminCreds struct {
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

// InitCreds generates admin credentials and writes them atomically to
// <dir>/admin-creds.json with mode 0600. The password is hashed with argon2id,
// a TOTP secret is generated, and 10 recovery codes are created and stored as
// bcrypt hashes. Plaintext recovery codes are printed to stderr.
func InitCreds(dir, password string) ([]string, error) {
	hash, err := hashPassword(password)
	if err != nil {
		return nil, fmt.Errorf("hashing password: %w", err)
	}
	secret, err := GenerateSecret()
	if err != nil {
		return nil, fmt.Errorf("generating TOTP secret: %w", err)
	}
	codes, codeHashes, err := generateRecoveryCodes(10)
	if err != nil {
		return nil, fmt.Errorf("generating recovery codes: %w", err)
	}
	creds := &AdminCreds{
		PasswordHash:  hash,
		TOTPSecret:    secret,
		RecoveryCodes: codeHashes,
		CreatedAt:     time.Now().UTC(),
	}
	if err := writeCredsAtomic(dir, creds); err != nil {
		return nil, err
	}
	return codes, nil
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

// VerifyPassword checks a plaintext password against the stored argon2id PHC hash.
func VerifyPassword(hash, password string) (bool, error) {
	salt, stored, params, err := parsePHC(hash)
	if err != nil {
		return false, err
	}
	derived := argon2.IDKey([]byte(password), salt, params.time, params.memory, uint8(params.threads), params.keyLen)
	return subtle.ConstantTimeCompare(stored, derived) == 1, nil
}

func hashPassword(password string) (string, error) {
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

func generateRecoveryCodes(n int) (plaintext, hashes []string, err error) {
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
		plaintext = append(plaintext, plain)
		hashes = append(hashes, string(hash))
	}
	return plaintext, hashes, nil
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
