package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
)

const bearerRevokedLog = "was revoked, or expired and was dropped, while its request was checked"

// bearerGet sends GET /api/v1/machines from ip with tok as its bearer token.
func (e *coreEnv) bearerGet(tok, ip string) *httptest.ResponseRecorder {
	return e.coreServe(coreFrom(coreWithToken(coreRequest(http.MethodGet, "/api/v1/machines", nil, nil), tok), ip))
}

// A token revoked while its own request is checked (admin.ErrTokenRevoked)
// is refused 401 like any invalid token, with the same body, but it is no
// guess: it never counts against the client IP, however often it happens,
// while the failures around it still do. Its log line shows at most the 12
// characters a token listing shows.
func TestBearerRevokedDuringCheckIsNotCounted(t *testing.T) {
	e := coreNewEnv(t)
	good := coreCreateToken(t, e.dir, "reader", "read")
	raced := coreCreateToken(t, e.dir, "raced", "read")
	unknown := "envmgr_" + strings.Repeat("0", 64)
	check := e.stack.guard.check
	e.stack.guard.check = func(dir, presented string) (admin.TokenRecord, error) {
		if presented == raced {
			return admin.TokenRecord{}, admin.ErrTokenRevoked
		}
		return check(dir, presented)
	}
	const client = "198.51.100.20"
	refused := func(what, tok string) {
		t.Helper()
		rec := e.bearerGet(tok, client)
		if rec.Code != http.StatusUnauthorized || coreErrorOf(rec) != "unauthenticated" {
			t.Fatalf("%s: %d %q, want 401 %q", what, rec.Code, coreErrorOf(rec), "unauthenticated")
		}
	}

	for i := 1; i < bearerMaxFailures; i++ {
		refused("unknown token", unknown)
	}
	for i := 1; i <= 2*bearerMaxFailures; i++ {
		refused("token revoked during its check", raced)
	}
	if rec := e.bearerGet(good, client); rec.Code != http.StatusOK {
		t.Fatalf("after %d failures and %d revoked-during-check refusals a valid token got %d %q, want 200",
			bearerMaxFailures-1, 2*bearerMaxFailures, rec.Code, coreErrorOf(rec))
	}
	refused("the last failure", unknown)
	if rec := e.bearerGet(good, client); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d failures a valid token got %d, want 429", bearerMaxFailures, rec.Code)
	}

	logs := e.webLog.String()
	if got := strings.Count(logs, "token authentication failed from "+client); got != bearerMaxFailures {
		t.Fatalf("logged %d failures, want %d:\n%s", got, bearerMaxFailures, logs)
	}
	if got := strings.Count(logs, "token from "+client+" "+bearerRevokedLog); got != 2*bearerMaxFailures {
		t.Fatalf("logged %d revoked-during-check refusals, want %d:\n%s", got, 2*bearerMaxFailures, logs)
	}
	if !strings.Contains(logs, `"`+raced[:tokenLogPrefixLen]+`"`) {
		t.Fatalf("log lacks the raced token's 12-character prefix:\n%s", logs)
	}
	if strings.Contains(logs, raced[:tokenLogPrefixLen+1]) || strings.Contains(logs, good[:tokenLogPrefixLen+1]) {
		t.Fatalf("log shows more than 12 characters of a token:\n%s", logs)
	}
}

// Through the real token check, every other refused token still counts
// against the client IP: unknown, malformed, expired, and revoked before the
// request came. Ten of them lock the IP out, and none is logged as revoked
// during its check.
func TestBearerOtherRefusalsStillCount(t *testing.T) {
	e := coreNewEnv(t)
	good := coreCreateToken(t, e.dir, "reader", "read")
	expired := coreCreateToken(t, e.dir, "old", "read")
	revoked := coreCreateToken(t, e.dir, "gone", "read")
	if err := admin.RevokeToken(e.dir, "gone"); err != nil {
		t.Fatal(err)
	}
	// Last: every token write drops expired records from the file.
	bearerExpireToken(t, e.dir, "old")
	if _, err := admin.Authenticate(e.dir, expired); !errors.Is(err, admin.ErrTokenExpired) {
		t.Fatalf("the expired token checks as %v", err)
	}
	if _, err := admin.Authenticate(e.dir, revoked); !errors.Is(err, admin.ErrTokenInvalid) || errors.Is(err, admin.ErrTokenRevoked) {
		t.Fatalf("the token revoked before the request checks as %v", err)
	}
	refusals := []struct{ what, token string }{
		{"unknown", "envmgr_" + strings.Repeat("0", 64)},
		{"malformed", "not-a-token"},
		{"expired", expired},
		{"revoked before the request", revoked},
	}
	const client = "198.51.100.21"
	for i := 0; i < bearerMaxFailures; i++ {
		c := refusals[i%len(refusals)]
		if rec := e.bearerGet(c.token, client); rec.Code != http.StatusUnauthorized || coreErrorOf(rec) != "unauthenticated" {
			t.Fatalf("%s token (attempt %d): %d %q, want 401", c.what, i+1, rec.Code, coreErrorOf(rec))
		}
	}
	if rec := e.bearerGet(good, client); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d refused tokens a valid token got %d, want 429", bearerMaxFailures, rec.Code)
	}
	logs := e.webLog.String()
	if got := strings.Count(logs, "token authentication failed from "+client); got != bearerMaxFailures {
		t.Fatalf("logged %d failures, want %d:\n%s", got, bearerMaxFailures, logs)
	}
	if strings.Contains(logs, bearerRevokedLog) {
		t.Fatalf("a refusal was logged as revoked during its check:\n%s", logs)
	}
}

// bearerExpireToken rewrites name's record in dir's tokens.json so it
// expired a minute ago.
func bearerExpireToken(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, "tokens.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []admin.TokenRecord
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for i := range list {
		if list[i].Name == name {
			list[i].ExpiresAt = time.Now().Add(-time.Minute).UTC()
			found = true
		}
	}
	if !found {
		t.Fatalf("no stored token %q", name)
	}
	if b, err = json.Marshal(list); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
