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

	"github.com/andradev-io/environment-manager/internal/filelock"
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

// InitCreds generates admin credentials for username and writes them to
// <dir>/admin-creds.json with mode 0600 through CreateCreds, so it never
// replaces an existing admin (ErrAdminExists). The password is hashed with
// argon2id, a TOTP secret is generated, 10 recovery codes are created and
// stored as bcrypt hashes, and a new admin id is made. It returns the
// plaintext recovery codes and the creds written, so the caller needs no
// reload for the QR code.
func InitCreds(dir, username, password string) ([]string, *AdminCreds, error) {
	creds, codes, err := newCreds(username, password)
	if err != nil {
		return nil, nil, err
	}
	if err := CreateCreds(dir, creds); err != nil {
		return nil, nil, err
	}
	return codes, creds, nil
}

// ReinitCreds is InitCreds for admin init --force: it replaces the existing
// file through ReplaceCreds (never a moment without the file). With
// keepAdminID the current file's admin id is kept, so the earlier admin's
// sessions and tokens stay valid; when that id cannot be read (a missing,
// unreadable or undecodable file, or one without an id) a new id is made
// instead, which the caller sees in the returned creds. Without keepAdminID a
// new id is always made, which cuts off every earlier session and token.
func ReinitCreds(dir, username, password string, keepAdminID bool) ([]string, *AdminCreds, error) {
	creds, codes, err := newCreds(username, password)
	if err != nil {
		return nil, nil, err
	}
	if keepAdminID {
		if id, err := CurrentAdminID(dir); err == nil {
			creds.AdminID = id
		}
	}
	if creds.AdminID == "" {
		if creds.AdminID, err = newAdminID(); err != nil {
			return nil, nil, err
		}
	}
	if err := ReplaceCreds(dir, creds); err != nil {
		return nil, nil, err
	}
	return codes, creds, nil
}

// newCreds builds the creds of a new admin (without an admin id: CreateCreds
// or ReinitCreds sets it) and returns them with the plaintext recovery codes.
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

// newAdminID returns a new admin id: 16 random bytes as 32 hex characters.
func newAdminID() (string, error) { return randomHex(16) }

// credsLockFile is the creds lock every write of admin-creds.json takes.
const credsLockFile = "admin-creds.lock"

// credsLockWait bounds the wait for the creds lock (ErrCredsBusy after it);
// a variable so tests can shorten it.
var credsLockWait = 2 * time.Second

// Rename retry on Windows (ReplaceCreds, ConsumeRecoveryCode, EnsureAdminID):
// an antivirus or indexer holding the file makes the rename fail with
// "access denied" or a sharing violation for a moment.
const (
	renameRetries    = 10
	renameRetryPause = 100 * time.Millisecond
)

// File system seams: tests replace them to reach outcomes they cannot cause
// (a volume without hard links, a sharing violation, a writer that slips in
// between the existence check and the publish). Production code never
// changes them.
var (
	credsLstat      = os.Lstat
	linkFile        = os.Link
	renameFile      = os.Rename
	afterCredsCheck = func() {}
)

// lockCreds takes the creds lock, waiting at most credsLockWait. A lock that
// stays busy is ErrCredsBusy.
func lockCreds(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	unlock, err := filelock.TryLockFor(filepath.Join(dir, credsLockFile), credsLockWait)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, ErrCredsBusy
	}
	if err != nil {
		return nil, err
	}
	return unlock, nil
}

// CreateCreds writes c as the first admin, with a new admin id (set in c):
// under the creds lock (ErrCredsBusy when it is not free within 2 s) it checks
// that no admin exists (ErrAdminExists), writes a random O_EXCL temp file
// (0600, fsynced) and publishes it with os.Link, which never replaces an
// existing file, so a writer that does not take the lock cannot be
// overwritten either (fs.ErrExist is ErrAdminExists). Only when the file
// system has no hard links does it fall back to a rename under the lock,
// after checking presence once more. The file appears whole either way.
func CreateCreds(dir string, c *AdminCreds) error {
	unlock, err := lockCreds(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if CredsPresent(dir) {
		return ErrAdminExists
	}
	id, err := newAdminID()
	if err != nil {
		return err
	}
	c.AdminID = id
	tmp, err := writeCredsTemp(dir, c)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	afterCredsCheck()
	final := filepath.Join(dir, credsFile)
	err = linkFile(tmp, final)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrExist):
		return ErrAdminExists
	case linkNotSupported(err):
		if CredsPresent(dir) {
			return ErrAdminExists
		}
		if err := renameFile(tmp, final); err != nil {
			return err
		}
	default:
		return err
	}
	syncDir(dir)
	return nil
}

// ReplaceCreds writes c over the existing admin-creds.json (admin init
// --force only) under the creds lock: a random temp file renamed over the old
// one (retried on Windows while another process holds it), so there is never
// a moment without the file. An empty c.AdminID gets a new id.
func ReplaceCreds(dir string, c *AdminCreds) error {
	unlock, err := lockCreds(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if c.AdminID == "" {
		if c.AdminID, err = newAdminID(); err != nil {
			return err
		}
	}
	return replaceCredsLocked(dir, c)
}

// replaceCredsLocked writes c through a random temp file renamed over
// admin-creds.json. The caller holds the creds lock.
func replaceCredsLocked(dir string, c *AdminCreds) error {
	tmp, err := writeCredsTemp(dir, c)
	if err != nil {
		return err
	}
	if err := renameWithRetry(tmp, filepath.Join(dir, credsFile)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// rewriteCredsLocked replaces admin-creds.json with c only while it still
// exists: a file removed meanwhile is never written again (ErrCredsNotExist),
// so a recovery login or the admin-id migration cannot recreate a deleted
// admin. The caller holds the creds lock.
func rewriteCredsLocked(dir string, c *AdminCreds) error {
	if _, err := credsLstat(filepath.Join(dir, credsFile)); errors.Is(err, fs.ErrNotExist) {
		return ErrCredsNotExist
	}
	return replaceCredsLocked(dir, c)
}

// renameWithRetry renames tmp over final, retrying on Windows while another
// process holds final open.
func renameWithRetry(tmp, final string) error {
	var err error
	for i := 0; i < renameRetries; i++ {
		if err = renameFile(tmp, final); err == nil || !renameRetryable(err) {
			return err
		}
		time.Sleep(renameRetryPause)
	}
	return err
}

// writeCredsTemp writes c to a new temp file admin-creds.json.<16 hex>.tmp
// (O_CREATE|O_EXCL, 0600), fsyncs and closes it, and returns its path. A
// failure removes it. No fixed temp name is used, so an
// admin-creds.json.tmp left by an older envmgr is never read or reused.
func writeCredsTemp(dir string, c *AdminCreds) (string, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	suffix, err := randomHex(8)
	if err != nil {
		return "", err
	}
	tmp := filepath.Join(dir, credsFile+"."+suffix+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	if err := errors.Join(werr, serr, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// CredsPresent reports whether an admin exists: true unless os.Lstat of
// <dir>/admin-creds.json answers fs.ErrNotExist. A permission or I/O error,
// a directory, a link, an empty or a corrupt file all count as present, so a
// broken file never reopens the first-run setup (fail closed).
func CredsPresent(dir string) bool {
	_, err := credsLstat(filepath.Join(dir, credsFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// credsReadFile reads admin-creds.json; a seam so tests can answer a sharing
// violation.
var credsReadFile = os.ReadFile

// Read retry on Windows: a read at the instant a rename replaces the file
// fails with a sharing violation.
const (
	readRetries    = 5
	readRetryPause = 20 * time.Millisecond
)

// readCredsBytes reads admin-creds.json, retrying a Windows sharing
// violation up to 5 times, 20 ms apart.
func readCredsBytes(dir string) ([]byte, error) {
	p := filepath.Join(dir, credsFile)
	var b []byte
	var err error
	for i := 0; i < readRetries; i++ {
		if b, err = credsReadFile(p); err == nil || !sharingViolation(err) {
			return b, err
		}
		time.Sleep(readRetryPause)
	}
	return b, err
}

// invalidUsernameText is LoadCreds' refusal of a stored username that breaks
// the rule.
const invalidUsernameText = "admin-creds.json: invalid username (run 'envmgr parent admin init --force')"

// LoadCreds reads and parses admin-creds.json from dir. Returns
// ErrCredsNotExist when the file is missing. A file made before phase G (no
// username) is read with DefaultUsername; the file itself is not rewritten
// (the next write stores the username loaded). A stored username that breaks
// the rule is refused.
func LoadCreds(dir string) (*AdminCreds, error) {
	b, err := readCredsBytes(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrCredsNotExist
	}
	if err != nil {
		return nil, err
	}
	return parseCreds(b)
}

func parseCreds(b []byte) (*AdminCreds, error) {
	var c AdminCreds
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", credsFile, err)
	}
	if c.Username == "" {
		c.Username = DefaultUsername
	}
	if ValidateUsername(c.Username) != nil {
		return nil, errors.New(invalidUsernameText)
	}
	return &c, nil
}

// compareRecoveryHash is the bcrypt comparison of a recovery code; a seam so
// tests can count the comparisons. Production code never changes it.
var compareRecoveryHash = bcrypt.CompareHashAndPassword

// matchRecoveryCode compares code with every hash, without an early exit,
// and returns the index of the last match or -1.
func matchRecoveryCode(hashes []string, code string) int {
	idx := -1
	for i, h := range hashes {
		if compareRecoveryHash([]byte(h), []byte(code)) == nil {
			idx = i
		}
	}
	return idx
}

// ConsumeRecoveryCode compares code with every stored bcrypt hash (no early
// exit), removes the matching entry and rewrites the file, and returns true;
// false when no code matches. The code is accepted with or without the dashes
// and spaces of the printed form (FormatRecoveryCode), in any case. The
// comparisons run outside the creds lock; the removal re-reads the file under
// it, so two logins can never both use one code, and a file removed meanwhile
// is never written again (ErrCredsNotExist): a recovery login must never
// recreate a deleted admin.
func ConsumeRecoveryCode(dir, code string) (bool, error) {
	code = normalizeRecoveryCode(code)
	c, err := LoadCreds(dir)
	if err != nil {
		return false, err
	}
	idx := matchRecoveryCode(c.RecoveryCodes, code)
	if idx < 0 {
		return false, nil
	}
	matched := c.RecoveryCodes[idx]
	unlock, err := lockCreds(dir)
	if err != nil {
		return false, err
	}
	defer unlock()
	cur, err := LoadCreds(dir)
	if err != nil {
		return false, err
	}
	at := -1
	for i, h := range cur.RecoveryCodes {
		if h == matched {
			at = i
		}
	}
	if at < 0 {
		return false, nil // used by another login meanwhile
	}
	cur.RecoveryCodes = append(cur.RecoveryCodes[:at], cur.RecoveryCodes[at+1:]...)
	if err := rewriteCredsLocked(dir, cur); err != nil {
		return false, err
	}
	return true, nil
}

// ScanRecoveryCodes compares code with every stored recovery-code hash of
// creds without an early exit, consuming and writing nothing. A login runs
// it for every request that carries a recovery code and fails before the
// second factor, so a wrong username or password costs the same bcrypt work
// as a wrong code.
func ScanRecoveryCodes(creds *AdminCreds, code string) bool {
	if creds == nil {
		return false
	}
	return matchRecoveryCode(creds.RecoveryCodes, normalizeRecoveryCode(code)) >= 0
}

// normalizeRecoveryCode strips the dashes and spaces of the printed form and
// lower-cases the code: the stored hashes are of the bare lower-case code.
func normalizeRecoveryCode(code string) string {
	return strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(code))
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
