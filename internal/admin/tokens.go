package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// API tokens (phase D2): bearer tokens for /api/v1 with scopes and a required
// expiry. The plaintext token is shown once at create; the file stores only a
// bcrypt hash. Owned by internal/admin like the other credential-shaped files
// (admin-creds.json); internal/web serves it through this package's API.

const tokensFile = "tokens.json"

// TokenPrefix marks a string as an envmgr API token so log and secret
// scanners can recognize a leaked one (same motivation as sk-/ghp_).
const TokenPrefix = "envmgr_"

// maxActiveTokens caps the number of active (unexpired, unrevoked) tokens.
const maxActiveTokens = 20

// Scopes: read covers every GET; the write scopes map to the phase C writes
// (profiles:write), hosts endpoints (hosts:write), phase E dotfiles (reserved),
// phase F package requests (reserved) and webhook administration.
var ValidScopes = map[string]bool{
	"read":             true,
	"profiles:write":   true,
	"hosts:write":      true,
	"dotfiles:write":   true,
	"packages:request": true,
	"webhooks:admin":   true,
}

// ValidTokenScopes reports whether every entry of scopes is a known scope.
func ValidTokenScopes(scopes []string) bool {
	if len(scopes) == 0 {
		return false
	}
	for _, s := range scopes {
		if !ValidScopes[s] {
			return false
		}
	}
	return true
}

// TokenRecord is one stored token: hash only, never the plaintext. Prefix is
// the first 12 characters of the plaintext (incl. envmgr_) so listings can
// identify a token without serving the token itself.
type TokenRecord struct {
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Hash       string     `json:"hash"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

// tokenPrefixOf returns the first 12 characters of a plaintext token.
func tokenPrefixOf(plain string) string {
	if len(plain) > 12 {
		return plain[:12]
	}
	return plain
}

// HasScope reports whether the token holds the given scope.
func (t TokenRecord) HasScope(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Expired reports whether the token is past its required expiry.
func (t TokenRecord) Expired(now time.Time) bool {
	return !now.Before(t.ExpiresAt)
}

// Sentinel errors for Authenticate: the caller (the withAuth middleware)
// maps them onto 401 without leaking which one it was in the body.
var (
	ErrTokenInvalid = errors.New("invalid token")
	ErrTokenExpired = errors.New("token expired")
)

// ErrTokenNotFound means RevokeToken was asked for an unknown name.
var ErrTokenNotFound = errors.New("token not found")

// Errors CreateToken, ValidateTokenName and ParseExpiry wrap with %w so the
// REST API and the CLI can map them (400 for the invalid ones, 409 for
// ErrTokenExists and ErrTooManyTokens). Their text is safe to show: it never
// holds a path, a hash or a token.
var (
	ErrInvalidTokenName = errors.New("invalid token name")
	ErrInvalidScopes    = errors.New("invalid scopes")
	ErrInvalidExpiry    = errors.New("invalid expiry")
	ErrTokenExists      = errors.New("a token with this name already exists")
	ErrTooManyTokens    = errors.New("too many active tokens")
)

// validBearerToken shape-checks a presented token (envmgr_ + 64 hex chars)
// before any hash comparison, so garbage input never reaches bcrypt.
func validBearerToken(tok string) bool {
	if !strings.HasPrefix(tok, TokenPrefix) {
		return false
	}
	hexPart := tok[len(TokenPrefix):]
	if len(hexPart) != 64 {
		return false
	}
	for _, c := range hexPart {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func loadTokens(parentDir string) ([]TokenRecord, error) {
	p := filepath.Join(parentDir, tokensFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return []TokenRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []TokenRecord
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", tokensFile, err)
	}
	if out == nil {
		out = []TokenRecord{}
	}
	return out, nil
}

func saveTokens(parentDir string, list []TokenRecord) error {
	// Expired tokens are dropped on every write, per the design note.
	list = filterActive(list, time.Now())
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(parentDir, tokensFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// withTokensLock takes the dedicated cross-process tokens.lock (same
// O_CREATE|O_EXCL pattern as the hub state lock; reimplemented locally so
// internal/admin does not import internal/remote).
func withTokensLock(parentDir string, fn func() error) error {
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(parentDir, "tokens.lock")
	deadline := time.Now().Add(10 * time.Second)
	for {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			f.Close()
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, serr := os.Stat(p); serr == nil && time.Since(st.ModTime()) > 30*time.Second {
			_ = os.Remove(p) // holder died
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("token store is locked (%s); remove it if no envmgr parent command is running", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(p)
	return fn()
}

// ParseExpiry parses the --expires value: "90d"|"30d"|"365d" day forms or an
// ISO date "2027-03-01" (expiry at midnight UTC of that date).
func ParseExpiry(v string) (time.Time, error) {
	if d, ok := strings.CutSuffix(v, "d"); ok && d != "" {
		var days int
		if _, err := fmt.Sscanf(d, "%d", &days); err != nil || days <= 0 || fmt.Sprint(days) != d {
			return time.Time{}, fmt.Errorf("invalid expiry %q (use 90d, 30d, 365d or an ISO date)", v)
		}
		return time.Now().UTC().AddDate(0, 0, days), nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid expiry %q (use 90d, 30d, 365d or an ISO date)", v)
	}
	return t.UTC(), nil
}

// CreateToken generates a plaintext token (shown once), stores only its
// bcrypt hash under the tokens.lock, and returns the plaintext and record.
// Expiry is required; duplicate active names get an error.
func CreateToken(parentDir, name string, scopes []string, expires time.Time) (string, TokenRecord, error) {
	if name == "" {
		return "", TokenRecord{}, errors.New("token name is required")
	}
	if !ValidTokenScopes(scopes) {
		return "", TokenRecord{}, fmt.Errorf("invalid scopes (valid: read, profiles:write, hosts:write, dotfiles:write, packages:request, webhooks:admin)")
	}
	if expires.IsZero() || !time.Now().Before(expires) {
		return "", TokenRecord{}, errors.New("expiry is required and must be in the future")
	}
	var plain string
	var rec TokenRecord
	err := withTokensLock(parentDir, func() error {
		list, err := loadTokens(parentDir)
		if err != nil {
			return err
		}
		list, err = dropExpired(parentDir, list)
		if err != nil {
			return err
		}
		for _, t := range list {
			if t.Name == name {
				return fmt.Errorf("a token named %q already exists", name)
			}
		}
		if len(list) >= maxActiveTokens {
			return fmt.Errorf("too many active tokens (max %d); revoke one first", maxActiveTokens)
		}
		plain, err = randomHex(32)
		if err != nil {
			return err
		}
		plain = TokenPrefix + plain
		h, err := bcrypt.GenerateFromPassword([]byte(plain), 10)
		if err != nil {
			return err
		}
		rec = TokenRecord{Name: name, Prefix: tokenPrefixOf(plain), Hash: string(h), Scopes: scopes, CreatedAt: time.Now().UTC(), ExpiresAt: expires.UTC()}
		return saveTokens(parentDir, append(list, rec))
	})
	if err != nil {
		return "", TokenRecord{}, err
	}
	return plain, rec, nil
}

// ListTokens returns the active tokens (expired dropped), sorted by name.
func ListTokens(parentDir string) ([]TokenRecord, error) {
	list, err := loadTokens(parentDir)
	if err != nil {
		return nil, err
	}
	active, err := dropExpired(parentDir, list)
	if err != nil {
		return nil, err
	}
	sort.Slice(active, func(i, j int) bool { return active[i].Name < active[j].Name })
	return active, nil
}

// RevokeToken removes a token by name. Unknown names get an error.
func RevokeToken(parentDir, name string) error {
	err := withTokensLock(parentDir, func() error {
		list, err := loadTokens(parentDir)
		if err != nil {
			return err
		}
		out := make([]TokenRecord, 0, len(list))
		found := false
		for _, t := range list {
			if t.Name == name {
				found = true
				continue
			}
			out = append(out, t)
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrTokenNotFound, name)
		}
		return saveTokens(parentDir, out)
	})
	return err
}

// Authenticate resolves a presented bearer token to its record by scanning
// the stored hashes. Expired or unknown tokens return an error. On success it
// updates lastUsedAt at most once per minute per token (write amplification
// guard), rewriting the file under the lock.
func Authenticate(parentDir, bearerToken string) (TokenRecord, error) {
	if !validBearerToken(bearerToken) {
		return TokenRecord{}, ErrTokenInvalid
	}
	list, err := loadTokens(parentDir)
	if err != nil {
		return TokenRecord{}, err
	}
	now := time.Now()
	idx := -1
	for i, t := range list {
		if bcrypt.CompareHashAndPassword([]byte(t.Hash), []byte(bearerToken)) == nil {
			idx = i // scan every entry: constant-ish time, matches ConsumeRecoveryCode
		}
	}
	if idx < 0 {
		return TokenRecord{}, ErrTokenInvalid
	}
	rec := list[idx]
	if rec.Expired(now) {
		return TokenRecord{}, ErrTokenExpired
	}
	if rec.LastUsedAt == nil || now.Sub(*rec.LastUsedAt) >= time.Minute {
		ts := now.UTC()
		rec.LastUsedAt = &ts
		list[idx].LastUsedAt = &ts
		_ = withTokensLock(parentDir, func() error { return saveTokens(parentDir, list) })
	}
	return rec, nil
}

func filterActive(list []TokenRecord, now time.Time) []TokenRecord {
	out := make([]TokenRecord, 0, len(list))
	for _, t := range list {
		if !t.Expired(now) {
			out = append(out, t)
		}
	}
	return out
}

// dropExpired returns the active tokens and, when any expired, persists the
// drop so the file matches what callers see.
func dropExpired(parentDir string, list []TokenRecord) ([]TokenRecord, error) {
	out := filterActive(list, time.Now())
	if len(out) == len(list) {
		return list, nil
	}
	err := withTokensLock(parentDir, func() error { return saveTokens(parentDir, out) })
	if err != nil {
		return nil, err
	}
	return out, nil
}
