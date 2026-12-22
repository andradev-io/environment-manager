package admin

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// API tokens (phase D2): bearer tokens for /api/v1 with scopes and a required
// expiry. The plaintext token is shown once at create; the file stores only a
// bcrypt hash. Owned by internal/admin like the other credential-shaped files
// (admin-creds.json); internal/web serves it through this package's API.
//
// Concurrency: every write (create, revoke, the lastUsedAt update) is a
// read-modify-write inside withTokensLock that loads tokens.json after taking
// tokens.lock, so no write saves a list read before the lock: a revoke or a
// create that landed in between would be undone. Authenticate's check and
// ListTokens read without the lock: every write replaces the file by an
// atomic rename, so a reader sees the old list or the new one. ListTokens
// never writes; Authenticate's only write is the best-effort lastUsedAt
// update, itself a locked read-modify-write (touchLastUsed).

const (
	tokensFile     = "tokens.json"
	tokensLockFile = "tokens.lock"
)

// TokenPrefix marks a string as an envmgr API token so log and secret
// scanners can recognize a leaked one (same motivation as sk-/ghp_).
const TokenPrefix = "envmgr_"

// tokenPrefixLen is the length of a token's public start (TokenPrefix and 5
// hex characters): listings show it and Authenticate selects records by it.
const tokenPrefixLen = 12

// maxActiveTokens caps the number of active (unexpired, unrevoked) tokens.
const maxActiveTokens = 20

// maxTokenNameLen bounds a token name (D8).
const maxTokenNameLen = 64

// tokenBcryptCost is the owner-pinned bcrypt cost of a stored token hash.
const tokenBcryptCost = 10

// maxExpiryDays is the longest token lifetime (D9): a day count up to 366, or
// a date up to 366 days after today (UTC).
const maxExpiryDays = 366

// lastUsedEvery throttles the lastUsedAt write to once a minute per token, so
// a busy client does not rewrite tokens.json on every request.
const lastUsedEvery = time.Minute

// Scopes: read covers every GET; the write scopes map to the phase C writes
// (profiles:write), hosts endpoints (hosts:write), the phase E dotfiles
// routes (dotfiles:write: status, plan, pull and unlink; a real link is
// session-only and never takes a token), the phase F package request routes
// (packages:request: read a machine's options, create a request, which a
// token only stores as a held draft that a session must send with a TOTP
// re-check, and cancel one; send is session-only and never takes a token)
// and webhook administration.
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
	// AdminID is the admin id of the creds the token was made under
	// (phase G); the hub refuses a token whose id differs from the current
	// file's, and an unbound token ("") never works.
	AdminID string `json:"adminId,omitempty"`
}

// tokenPrefixOf returns the first 12 characters of a plaintext token.
func tokenPrefixOf(plain string) string {
	if len(plain) > tokenPrefixLen {
		return plain[:tokenPrefixLen]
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

// ErrTokenRevoked is the refusal of a token that matched a record in
// Authenticate's lock-free read but was gone from tokens.json when its use
// was recorded: it was revoked, or revoked and created again, while the
// request was checked, or it expired during the check and another write
// removed it meanwhile (saveTokens drops expired records on every write, so
// any create, revoke or lastUsedAt update of another token can prune it).
// The three cases are reported the same way, under a text that names only
// the revoke. It wraps ErrTokenInvalid, so a caller that only tests for that
// refuses it as well; the withAuth middleware tests for it first and does
// not count it as a failed attempt, since the client presented a token that
// was valid a moment before (no guess).
var ErrTokenRevoked = fmt.Errorf("%w: revoked while the request was checked", ErrTokenInvalid)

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

// tokenError carries the message users read (the text the CLI prints, the
// REST API answers and other packages' tests match) and the sentinel it
// stands for, so callers branch with errors.Is without the text changing.
type tokenError struct {
	kind error
	msg  string
}

func (e *tokenError) Error() string { return e.msg }
func (e *tokenError) Unwrap() error { return e.kind }

func tokenErrorf(kind error, format string, args ...any) error {
	return &tokenError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

// quoteInput quotes user input for an error message, cut to 32 bytes so a
// huge value is never echoed back whole.
func quoteInput(v string) string {
	const limit = 32
	if len(v) > limit {
		return strconv.Quote(v[:limit]) + "..."
	}
	return strconv.Quote(v)
}

// ValidateTokenName checks a token name (D8): 1 to 64 characters, the first
// a letter or digit, the rest letters, digits, '.', '_' or '-'. The leading
// letter or digit keeps out "." and ".." (a browser collapses them in a URL
// path, so the panel could never revoke them) and a leading '-' (read as a
// flag by `envmgr parent token revoke`). Failures wrap ErrInvalidTokenName.
func ValidateTokenName(name string) error {
	if name == "" {
		return tokenErrorf(ErrInvalidTokenName, "token name is required")
	}
	if len(name) > maxTokenNameLen || !tokenNameChars(name) {
		return tokenErrorf(ErrInvalidTokenName, "invalid token name: use 1 to %d characters from A-Z, a-z, 0-9, '.', '_' and '-', starting with a letter or digit", maxTokenNameLen)
	}
	return nil
}

// tokenNameChars checks the characters byte by byte: anything outside ASCII
// (every byte of a multi-byte character is >= 0x80) is refused.
func tokenNameChars(name string) bool {
	for i := 0; i < len(name); i++ {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if alnum || i > 0 && (c == '.' || c == '_' || c == '-') {
			continue
		}
		return false
	}
	return true
}

// validBearerToken shape-checks a presented token (envmgr_ + 64 hex chars)
// before any file read or hash comparison, so garbage input never reaches
// bcrypt.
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

// The bcrypt calls go through these variables so tests can count the
// compares Authenticate makes (D7) and keep timing tests about the lock
// rather than the hash. Production code never changes them.
var (
	hashTokenSecret = func(plain []byte) ([]byte, error) {
		return bcrypt.GenerateFromPassword(plain, tokenBcryptCost)
	}
	compareTokenHash = bcrypt.CompareHashAndPassword
)

// --- expiry (D9) ---

// ParseExpiry parses the --expires value (D9): "<N>d" with 1 <= N <= 366 is
// N days from now; an ISO date "YYYY-MM-DD" means valid through that whole
// day in UTC (the expiry instant is 00:00 UTC of the next day) and may be
// today up to 366 days after today (UTC). Anything else, a date in the past
// included, wraps ErrInvalidExpiry.
func ParseExpiry(v string) (time.Time, error) {
	return parseExpiryAt(v, time.Now())
}

func parseExpiryAt(v string, now time.Time) (time.Time, error) {
	if days, ok := strings.CutSuffix(v, "d"); ok {
		return parseExpiryDays(v, days, now)
	}
	return parseExpiryDate(v, now)
}

// parseExpiryDays reads the day form. Only the canonical decimal is taken
// ("+5d", "05d" and "1e2d" are refused), and the range check comes before
// any date arithmetic, so a huge count can never land past year 9999 (which
// time.Time cannot write as JSON).
func parseExpiryDays(v, days string, now time.Time) (time.Time, error) {
	n, err := strconv.Atoi(days)
	if err != nil || strconv.Itoa(n) != days {
		return time.Time{}, expiryFormError(v)
	}
	if n < 1 || n > maxExpiryDays {
		return time.Time{}, tokenErrorf(ErrInvalidExpiry, "invalid expiry %s: a day count must be from 1d to %dd", quoteInput(v), maxExpiryDays)
	}
	return now.UTC().AddDate(0, 0, n), nil
}

// parseExpiryDate reads the ISO date form; the round trip refuses anything
// time.Parse would also take that is not written exactly as YYYY-MM-DD.
func parseExpiryDate(v string, now time.Time) (time.Time, error) {
	day, err := time.Parse(time.DateOnly, v)
	if err != nil || day.Format(time.DateOnly) != v {
		return time.Time{}, expiryFormError(v)
	}
	end := day.AddDate(0, 0, 1) // valid through the whole named day, UTC
	if !now.Before(end) {
		return time.Time{}, tokenErrorf(ErrInvalidExpiry, "invalid expiry %s: the date is in the past (UTC)", quoteInput(v))
	}
	if end.After(latestExpiry(now)) {
		return time.Time{}, tokenErrorf(ErrInvalidExpiry, "invalid expiry %s: the date must be at most %d days after today (UTC)", quoteInput(v), maxExpiryDays)
	}
	return end, nil
}

func expiryFormError(v string) error {
	return tokenErrorf(ErrInvalidExpiry, "invalid expiry %s: use a day count from 1d to %dd (30d, 90d, 365d) or a date YYYY-MM-DD (valid through that day, UTC)", quoteInput(v), maxExpiryDays)
}

// latestExpiry is the latest expiry instant a token may have: the end of the
// day 366 days after today (UTC). The day form reaches at most now + 366
// days, which is earlier.
func latestExpiry(now time.Time) time.Time {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d+maxExpiryDays+1, 0, 0, 0, 0, time.UTC)
}

// checkExpiry enforces D9 on the instant CreateToken stores, whoever
// produced it (the CLI, the REST API or a direct caller).
func checkExpiry(expires, now time.Time) error {
	if expires.IsZero() || !now.Before(expires) {
		return tokenErrorf(ErrInvalidExpiry, "expiry is required and must be in the future")
	}
	if expires.After(latestExpiry(now)) {
		return tokenErrorf(ErrInvalidExpiry, "expiry must be at most %d days ahead", maxExpiryDays)
	}
	return nil
}

// --- the token file ---

// Retry and lock timings. A holder keeps tokens.lock for a file read and a
// file write (the bcrypt hash is computed before the lock is taken), far
// below tokensLockStaleAfter, so an older lock was left by a holder that
// died.
const (
	tokensLockStaleAfter = 30 * time.Second
	tokensLockPoll       = 10 * time.Millisecond
	tokensFileRetries    = 50 // times tokensLockPoll: long enough for a Windows sharing conflict to clear
	tokensLockBreak      = ".break"
)

// tokensLockWait bounds how long create and revoke wait for the lock; a
// variable so tests can shorten it.
var tokensLockWait = 10 * time.Second

// lastUsedLockWait bounds the wait of the best-effort lastUsedAt write on
// the request path: a busy or stuck lock delays a request by at most this
// much, then the update is skipped.
const lastUsedLockWait = 100 * time.Millisecond

// readTokensFile reads a file the token store replaces by rename (or the
// lock file), retrying briefly: Windows refuses to open a file at the
// instant another process renames over it or deletes it.
func readTokensFile(path string) ([]byte, error) {
	for i := 0; ; i++ {
		b, err := os.ReadFile(path)
		if err == nil || errors.Is(err, os.ErrNotExist) || i >= tokensFileRetries {
			return b, err
		}
		time.Sleep(tokensLockPoll)
	}
}

// writeTokensFile replaces path atomically: data goes to a fresh 0600 temp
// file in the same directory (os.CreateTemp) that is renamed over path. The
// rename is retried briefly because Windows refuses to replace a file
// another process has open, such as a hub reading tokens.json to
// authenticate a request; the temp file is removed when it finally fails.
func writeTokensFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	for i := 0; ; i++ {
		err = os.Rename(tmp, path)
		if err == nil || i >= tokensFileRetries {
			break
		}
		time.Sleep(tokensLockPoll)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func loadTokens(parentDir string) ([]TokenRecord, error) {
	b, err := readTokensFile(filepath.Join(parentDir, tokensFile))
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

// saveTokens writes list as tokens.json, dropping expired records on every
// write (the design note's "cleaned on the next write"); a token that
// expires while its own request is checked can be dropped that way, which
// Authenticate reports as ErrTokenRevoked. Only tokensTx.save calls it:
// inside the lock, with a list loaded inside that same lock.
func saveTokens(parentDir string, list []TokenRecord) error {
	list = filterActive(list, time.Now())
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeTokensFile(filepath.Join(parentDir, tokensFile), b)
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

// --- tokens.lock ---

// tokensTx is the token store seen from inside withTokensLock: load reads
// the current file, save writes only while this holder still owns the lock.
// Every write goes through save, so no write can use a list read outside
// the lock.
type tokensTx struct {
	dir   string
	lock  string // lock file path
	owner string // this holder's token, written into the lock file
}

func (tx tokensTx) load() ([]TokenRecord, error) { return loadTokens(tx.dir) }

func (tx tokensTx) save(list []TokenRecord) error {
	if err := tx.owns(); err != nil {
		return err
	}
	return saveTokens(tx.dir, list)
}

// owns fails unless the lock file still holds this holder's token: a holder
// paused past tokensLockStaleAfter (sleep, VM pause, debugger) can have its
// lock broken and taken by another writer, and must not write over that
// writer's changes.
func (tx tokensTx) owns() error {
	if b, err := readTokensFile(tx.lock); err == nil && string(b) == tx.owner {
		return nil
	}
	return fmt.Errorf("token store lock %s was broken as stale (was the process paused?); nothing was written, run it again", tx.lock)
}

// withTokensLock runs fn holding tokens.lock, the cross-process lock every
// token write takes (a running hub and `envmgr parent token` are different
// processes), waiting at most wait for it. It follows the hub state lock
// (internal/remote) and the profile store lock (internal/profile), copied
// because internal/admin must not import them: on Windows "access denied"
// means the previous holder's lock file is still being deleted (busy, not
// fatal); a lock left by a crashed holder is broken by breakStaleTokensLock,
// which no two waiters can both do; a lock that cannot be broken is waited
// on like a held one, never spun on; release removes the lock only while it
// still holds this holder's token.
func withTokensLock(parentDir string, wait time.Duration, fn func(tx tokensTx) error) error {
	if err := os.MkdirAll(parentDir, 0o700); err != nil {
		return err
	}
	owner, err := newTokensLockOwner()
	if err != nil {
		return err
	}
	tx := tokensTx{dir: parentDir, lock: filepath.Join(parentDir, tokensLockFile), owner: owner}
	if err := acquireTokensLock(tx.lock, owner, wait); err != nil {
		return err
	}
	defer releaseTokensLock(tx.lock, owner)
	return fn(tx)
}

func acquireTokensLock(path, owner string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		created, err := createTokensLockFile(path, owner)
		if created {
			return nil
		}
		if err != nil && !transientTokensLockError(err) {
			return fmt.Errorf("token store lock %s: %w", path, err)
		}
		if breakStaleTokensLock(path) {
			continue // the stale file is gone: try again at once
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("token store is locked (%s); remove it if no envmgr parent command is running", path)
		}
		time.Sleep(tokensLockPoll)
	}
}

// newTokensLockOwner returns the token a holder writes into the lock file:
// its pid (for a human reading the file) and 16 random bytes.
func newTokensLockOwner() (string, error) {
	r, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d %s", os.Getpid(), r), nil
}

// transientTokensLockError reports whether a failure to create the lock file
// can clear by itself: on Windows, creating it while the previous holder's
// file is still being deleted fails with "access denied".
func transientTokensLockError(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
}

// createTokensLockFile reports whether it created path holding owner. An
// existing file gives (false, nil); any other failure is returned.
func createTokensLockFile(path, owner string) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, werr := f.WriteString(owner)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(path)
		return false, err
	}
	return true, nil
}

// breakStaleTokensLock removes a lock whose holder died (older than
// tokensLockStaleAfter) and reports whether it did. Breakers serialize on a
// second lock file and re-check staleness while holding it, so of two
// waiters that saw the same stale lock, the second cannot remove the fresh
// lock the first one created after its break. A stale lock that cannot be
// removed (Windows: another process has it open) reports false, so the
// caller sleeps instead of spinning.
func breakStaleTokensLock(path string) bool {
	if !tokensLockStale(path) {
		return false
	}
	guard := path + tokensLockBreak
	if created, _ := createTokensLockFile(guard, ""); !created {
		if tokensLockStale(guard) {
			removeTokensLockFile(guard) // a breaker died between creating and removing it
		}
		return false
	}
	defer removeTokensLockFile(guard)
	afterTokensBreakGuard()
	if !tokensLockStale(path) {
		return false
	}
	return os.Remove(path) == nil
}

// afterTokensBreakGuard runs right after breakStaleTokensLock takes its
// guard, before the re-check. Tests use it to put a fresh lock in place at
// that moment, as a waiter that broke the same stale lock first would have;
// production code never changes it.
var afterTokensBreakGuard = func() {}

func tokensLockStale(path string) bool {
	st, err := os.Stat(path)
	return err == nil && time.Since(st.ModTime()) > tokensLockStaleAfter
}

// releaseTokensLock removes the lock unless it is gone or holds another
// owner: a lock broken as stale and taken by another process stays theirs.
// A lock that stays unreadable through the retries is removed, as the
// profile store does: leaving it would stall every writer for the stale age.
func releaseTokensLock(path, owner string) {
	b, err := readTokensFile(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && string(b) != owner) {
		return
	}
	removeTokensLockFile(path)
}

// removeTokensLockFile removes a lock or guard file, retrying because on
// Windows another process may have it open for a moment (reading its owner).
func removeTokensLockFile(path string) {
	for i := 0; i < tokensFileRetries; i++ {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(tokensLockPoll)
	}
}

// --- operations ---

// CreateToken generates a plaintext token (shown once), stores only its
// bcrypt hash under tokens.lock, and returns the plaintext and the record.
// The name must pass ValidateTokenName, the scopes ValidTokenScopes and the
// expiry D9 (in the future, at most 366 days after today, UTC); a name
// already used by an active token wraps ErrTokenExists, and a 21st active
// token ErrTooManyTokens.
func CreateToken(parentDir, name string, scopes []string, expires time.Time) (string, TokenRecord, error) {
	now := time.Now()
	if err := validateNewToken(name, scopes, expires, now); err != nil {
		return "", TokenRecord{}, err
	}
	plain, hash, err := newTokenSecret()
	if err != nil {
		return "", TokenRecord{}, err
	}
	// The token is bound to the current admin (phase G); with no admin, or
	// a creds file that cannot be read, it is stored unbound, and every
	// production check refuses an unbound token. Only a read of the creds
	// file: CreateToken never takes the creds lock (EnsureAdminID's lock
	// order).
	adminID, _ := CurrentAdminID(parentDir)
	rec := TokenRecord{Name: name, Prefix: tokenPrefixOf(plain), Hash: hash,
		Scopes: append([]string(nil), scopes...), CreatedAt: now.UTC(), ExpiresAt: expires.UTC(), AdminID: adminID}
	err = withTokensLock(parentDir, tokensLockWait, func(tx tokensTx) error {
		list, err := tx.load()
		if err != nil {
			return err
		}
		// Expired records are dropped here, in memory, and leave the file in
		// this same write: dropping them through a second lock would wait on
		// the lock this call already holds.
		list = filterActive(list, time.Now())
		if err := roomForToken(list, name); err != nil {
			return err
		}
		return tx.save(append(list, rec))
	})
	if err != nil {
		return "", TokenRecord{}, err
	}
	return plain, rec, nil
}

func validateNewToken(name string, scopes []string, expires, now time.Time) error {
	if err := ValidateTokenName(name); err != nil {
		return err
	}
	if !ValidTokenScopes(scopes) {
		return tokenErrorf(ErrInvalidScopes, "invalid scopes (valid: read, profiles:write, hosts:write, dotfiles:write, packages:request, webhooks:admin)")
	}
	return checkExpiry(expires, now)
}

// roomForToken checks that name is free among the active tokens and that one
// more token fits under maxActiveTokens.
func roomForToken(active []TokenRecord, name string) error {
	for _, t := range active {
		if t.Name == name {
			return tokenErrorf(ErrTokenExists, "a token named %q already exists", name)
		}
	}
	if len(active) >= maxActiveTokens {
		return tokenErrorf(ErrTooManyTokens, "too many active tokens (max %d); revoke one first", maxActiveTokens)
	}
	return nil
}

// newTokenSecret returns a fresh plaintext token and its bcrypt hash. It
// runs before the lock is taken, so the lock is never held for the hash.
func newTokenSecret() (string, string, error) {
	r, err := randomHex(32)
	if err != nil {
		return "", "", err
	}
	plain := TokenPrefix + r
	h, err := hashTokenSecret([]byte(plain))
	if err != nil {
		return "", "", err
	}
	return plain, string(h), nil
}

// ListTokens returns the active tokens, sorted by name. It never writes:
// expired records are filtered in memory and leave the file on the next
// write.
func ListTokens(parentDir string) ([]TokenRecord, error) {
	list, err := loadTokens(parentDir)
	if err != nil {
		return nil, err
	}
	active := filterActive(list, time.Now())
	sort.Slice(active, func(i, j int) bool { return active[i].Name < active[j].Name })
	return active, nil
}

// bindUnboundTokens binds every token record without an admin id to id,
// under the token store's lock, and returns how many it bound. Only
// EnsureAdminID calls it, once per home, after releasing the creds lock.
func bindUnboundTokens(parentDir, id string) (int, error) {
	n := 0
	err := withTokensLock(parentDir, tokensLockWait, func(tx tokensTx) error {
		list, err := tx.load()
		if err != nil {
			return err
		}
		for i := range list {
			if list[i].AdminID == "" {
				list[i].AdminID = id
				n++
			}
		}
		if n == 0 {
			return nil
		}
		return tx.save(list)
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// RevokeToken removes a token by name. Unknown names wrap ErrTokenNotFound.
// The next request with the token is refused: Authenticate re-reads the file
// on every call, and no writer can put a revoked record back.
func RevokeToken(parentDir, name string) error {
	return withTokensLock(parentDir, tokensLockWait, func(tx tokensTx) error {
		list, err := tx.load()
		if err != nil {
			return err
		}
		out := make([]TokenRecord, 0, len(list))
		for _, t := range list {
			if t.Name != name {
				out = append(out, t)
			}
		}
		if len(out) == len(list) {
			return fmt.Errorf("%w: %q", ErrTokenNotFound, name)
		}
		return tx.save(out)
	})
}

// Authenticate resolves a presented bearer token to its record. A malformed
// token costs no file read and no bcrypt; a well-formed one is compared only
// with the records whose stored prefix equals its own 12-character prefix
// (normally one record; none for a guessed token), D7. Unknown and expired
// tokens return ErrTokenInvalid and ErrTokenExpired; a token revoked while it
// was checked, or one that expired meanwhile and was pruned by a concurrent
// write, returns ErrTokenRevoked (touchLastUsed); a read or parse failure
// returns its own error. On success it records lastUsedAt, best effort and
// at most once a minute per token (touchLastUsed).
func Authenticate(parentDir, bearerToken string) (TokenRecord, error) {
	if !validBearerToken(bearerToken) {
		return TokenRecord{}, ErrTokenInvalid
	}
	// No lock: writes replace the file by an atomic rename, so this sees the
	// old or the new list, and a revoke is refused from the next request on.
	list, err := loadTokens(parentDir)
	if err != nil {
		return TokenRecord{}, err
	}
	rec, ok := matchToken(list, bearerToken)
	if !ok {
		return TokenRecord{}, ErrTokenInvalid
	}
	now := time.Now()
	if rec.Expired(now) {
		return TokenRecord{}, ErrTokenExpired
	}
	if !lastUsedDue(rec, now) {
		return rec, nil
	}
	return touchLastUsed(parentDir, rec, now)
}

// matchToken returns the record whose hash matches the plaintext, running
// bcrypt only for records whose stored prefix equals the plaintext's. The
// prefix is public (listings show it), so selecting on it gives nothing
// away; the constant-time compare just keeps it out of any timing debate.
func matchToken(list []TokenRecord, plain string) (TokenRecord, bool) {
	prefix := []byte(tokenPrefixOf(plain))
	for _, t := range list {
		if subtle.ConstantTimeCompare([]byte(t.Prefix), prefix) != 1 {
			continue
		}
		if compareTokenHash([]byte(t.Hash), []byte(plain)) == nil {
			return t, true
		}
	}
	return TokenRecord{}, false
}

// lastUsedDue reports whether rec's lastUsedAt is missing or at least a
// minute old.
func lastUsedDue(rec TokenRecord, now time.Time) bool {
	return rec.LastUsedAt == nil || now.Sub(*rec.LastUsedAt) >= lastUsedEvery
}

// touchLastUsed records this use of rec, best effort. It waits at most
// lastUsedLockWait for the lock (a busy or stuck lock skips the update and
// never holds up the request), re-reads tokens.json under the lock and
// changes only the record with rec's name and hash, so every other change
// made since the lock-free read stays. A record that is gone was revoked, or
// revoked and re-created, since that read, or it expired since and another
// write pruned it (saveTokens drops expired records): either way the request
// is refused with ErrTokenRevoked and nothing is written.
func touchLastUsed(parentDir string, rec TokenRecord, now time.Time) (TokenRecord, error) {
	used := now.UTC()
	gone := false
	_ = withTokensLock(parentDir, lastUsedLockWait, func(tx tokensTx) error {
		list, err := tx.load()
		if err != nil {
			return err
		}
		i := indexOfToken(list, rec)
		if i < 0 {
			gone = true
			return nil
		}
		if lastUsedDue(list[i], now) {
			list[i].LastUsedAt = &used
			if err := tx.save(list); err != nil {
				return err
			}
		}
		rec = list[i]
		return nil
	})
	if gone {
		return TokenRecord{}, ErrTokenRevoked
	}
	return rec, nil
}

// indexOfToken finds the record with rec's name and hash: a token revoked
// and re-created under the same name has another hash and is not rec.
func indexOfToken(list []TokenRecord, rec TokenRecord) int {
	for i, t := range list {
		if t.Name == rec.Name && t.Hash == rec.Hash {
			return i
		}
	}
	return -1
}
