package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// D10: POST /api/v1/tokens re-asks TOTP. Without a code it is 400, with a
// wrong one 401 "invalid TOTP code", and no token is created; with the
// current code it is 201, the token is shown once and the creation is
// audited without it.
func TestHdlTokenCreateNeedsTOTP(t *testing.T) {
	e := newHostsEnv(t)
	parent := e.state.Dir()
	body := map[string]any{"name": "ci", "scopes": []string{"read"}, "expires": "30d"}

	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "", body)
	hdlWant(t, "create without totp", rec, http.StatusBadRequest)
	if got := hdlErrorText(t, rec); got != "totp is required" {
		t.Fatalf("missing totp answered %q", got)
	}
	body["totp"] = hdlWrongCode(e.code(t))
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "", body)
	hdlWant(t, "create with a wrong totp", rec, http.StatusUnauthorized)
	if got := hdlErrorText(t, rec); got != "invalid TOTP code" {
		t.Fatalf("wrong totp answered %q", got)
	}
	if list, err := admin.ListTokens(parent); err != nil || len(list) != 0 {
		t.Fatalf("a token was created without a valid TOTP: %v %v", list, err)
	}

	body["totp"] = e.code(t)
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "", body)
	hdlWant(t, "create with the current totp", rec, http.StatusCreated)
	var cr struct {
		Token string                     `json:"token"`
		Info  map[string]json.RawMessage `json:"info"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cr.Token, admin.TokenPrefix) {
		t.Fatalf("token %q", cr.Token)
	}
	for _, k := range []string{"name", "prefix", "scopes", "createdAt", "expiresAt"} {
		if _, ok := cr.Info[k]; !ok {
			t.Fatalf("info lacks %q: %s", k, rec.Body.String())
		}
	}
	if _, used := cr.Info["lastUsedAt"]; used {
		t.Fatalf("a new token reports a last use: %s", rec.Body.String())
	}
	last := hdlLastEntry(t, parent)
	if last.Op != "tokens.create" || last.Target != "ci" || last.Who != "admin" || last.Result != "ok" {
		t.Fatalf("token create entry %+v", last)
	}
	for name, text := range map[string]string{"audit": hdlAuditRaw(t, parent), "web log": e.webLog.String()} {
		if strings.Contains(text, cr.Token) {
			t.Fatalf("the token reached the %s", name)
		}
	}
	// Replaying the code that created the token is refused.
	body["name"] = "ci2"
	hdlWant(t, "replayed totp", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "", body), http.StatusUnauthorized)
}

// hdlWrongCode returns a six-digit code that is not code.
func hdlWrongCode(code string) string {
	if code == "000000" {
		return "111111"
	}
	return "000000"
}

// D8/D9: bad input answers 400 BEFORE the TOTP re-check, so the step is not
// burned: the same code still creates the token afterwards.
func TestHdlTokenCreateInputBeforeTOTP(t *testing.T) {
	e := newHostsEnv(t)
	code := e.code(t)
	for _, c := range []struct {
		what string
		body map[string]any
	}{
		{"dot-dot name", map[string]any{"name": "..", "scopes": []string{"read"}, "expires": "30d", "totp": code}},
		{"name with a space", map[string]any{"name": "bad name", "scopes": []string{"read"}, "expires": "30d", "totp": code}},
		{"name too long", map[string]any{"name": strings.Repeat("n", 65), "scopes": []string{"read"}, "expires": "30d", "totp": code}},
		{"no scopes", map[string]any{"name": "ok", "scopes": []string{}, "expires": "30d", "totp": code}},
		{"no expiry", map[string]any{"name": "ok", "scopes": []string{"read"}, "totp": code}},
		{"garbage expiry", map[string]any{"name": "ok", "scopes": []string{"read"}, "expires": "soon", "totp": code}},
		{"past expiry", map[string]any{"name": "ok", "scopes": []string{"read"}, "expires": "2020-01-01", "totp": code}},
	} {
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "", c.body)
		hdlWant(t, c.what, rec, http.StatusBadRequest)
		if strings.Contains(rec.Body.String(), "internal") {
			t.Fatalf("%s answered as an internal error: %s", c.what, rec.Body.String())
		}
	}
	if raw := hdlAuditRaw(t, e.state.Dir()); raw != "" {
		t.Fatalf("refused input was audited: %s", raw)
	}
	hdlWant(t, "valid create with the same code", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tokens", e.sess, "",
		map[string]any{"name": "ok", "scopes": []string{"read"}, "expires": "30d", "totp": code}), http.StatusCreated)
}

// The CreateToken error mapping uses errors.Is on the admin sentinels;
// anything else is a generic 500 whose detail stays in the hub log.
func TestHdlTokenCreateErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		logged bool
	}{
		{fmt.Errorf("%w: %q", admin.ErrInvalidTokenName, ".."), http.StatusBadRequest, false},
		{fmt.Errorf("%w (valid: read)", admin.ErrInvalidScopes), http.StatusBadRequest, false},
		{fmt.Errorf("%w: must be in the future", admin.ErrInvalidExpiry), http.StatusBadRequest, false},
		{fmt.Errorf("%w: %q", admin.ErrTokenExists, "ci"), http.StatusConflict, false},
		{fmt.Errorf("%w (max 20)", admin.ErrTooManyTokens), http.StatusConflict, false},
		{errors.New(`token store is locked (C:\Users\someone\envmgr\parent\tokens.lock)`), http.StatusInternalServerError, true},
	}
	for _, c := range cases {
		status, msg, logged := hdlTokenCreateError(c.err)
		if status != c.status || logged != c.logged {
			t.Fatalf("%v: got %d logged=%v, want %d logged=%v", c.err, status, logged, c.status, c.logged)
		}
		if c.logged && msg != "internal error" {
			t.Fatalf("server fault answered with %q", msg)
		}
		if !c.logged && msg != c.err.Error() {
			t.Fatalf("%v answered %q", c.err, msg)
		}
	}
}

// REST-14: DELETE /api/v1/tokens/{name} checks the name: 400 for an invalid
// one, 404 for an unknown one, 200 and an audit entry for a real one.
func TestHdlTokenRevokeValidatesName(t *testing.T) {
	e := newHostsEnv(t)
	parent := e.state.Dir()
	hdlNewToken(t, parent, "old-ci", "read")
	hdlWant(t, "invalid name", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/tokens/bad%20name!", e.sess, "", nil), http.StatusBadRequest)
	hdlWant(t, "unknown name", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/tokens/nobody", e.sess, "", nil), http.StatusNotFound)
	if last := hdlLastEntry(t, parent); last.Op != "tokens.revoke" || last.Target != "nobody" || last.Result != "error" {
		t.Fatalf("unknown revoke entry %+v", last)
	}
	hdlWant(t, "revoke", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/tokens/old-ci", e.sess, "", nil), http.StatusOK)
	if last := hdlLastEntry(t, parent); last.Op != "tokens.revoke" || last.Target != "old-ci" || last.Result != "ok" {
		t.Fatalf("revoke entry %+v", last)
	}
	for _, en := range hdlAuditEntries(t, parent) {
		if strings.Contains(en.Target, "bad") {
			t.Fatalf("an invalid name reached the audit log: %+v", en)
		}
	}
}

// AUTH-05/D11: the TOTP re-check is session-only. A token request is
// refused with 403 before the limiter is consulted or charged, so however
// often a token tries, the admin is never locked out.
func TestHdlTOTPGateRefusesTokens(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	parent := e.state.Dir()
	tok := hdlNewToken(t, parent, "hosts-bot", "hosts:write")
	for i := 0; i < 2*revealMaxFailures; i++ {
		for _, path := range []string{"/api/v1/machines/kid/profiles/dev/apply", "/api/v1/machines/kid/hosts/apply"} {
			rec := hdlDo(t, e.handler, http.MethodPost, path, nil, tok, map[string]any{"totpCode": e.code(t), "dryRun": false})
			hdlWant(t, "token "+path, rec, http.StatusForbidden)
		}
	}
	// Called directly with a token request, the gate answers 403 and leaves
	// the limiter untouched.
	h := &apiHandlers{sessMgr: e.sessMgr, revealLimiter: newRevealLimiter(),
		credsLoader: func() (*admin.AdminCreds, error) { return admin.LoadCreds(parent) }}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", nil)
	r.RemoteAddr = "127.0.0.1:7777"
	r = setTokenContext(r, admin.TokenRecord{Name: "hosts-bot", Scopes: []string{"hosts:write"}})
	// The token wins even when a session is attached to the same request.
	both := setSessionContext(r, e.sess)
	for i := 0; i < 2*revealMaxFailures; i++ {
		for _, req := range []*http.Request{r, both} {
			rec := httptest.NewRecorder()
			if h.hdlTOTPGate(rec, req, "000000", "totp") {
				t.Fatal("a token passed the TOTP gate")
			}
			if rec.Code != http.StatusForbidden || hdlErrorText(t, rec) != hdlNotForTokens {
				t.Fatalf("token at the gate: %d %s", rec.Code, rec.Body.String())
			}
		}
	}
	h.revealLimiter.mu.Lock()
	charged := len(h.revealLimiter.keys)
	h.revealLimiter.mu.Unlock()
	if charged != 0 {
		t.Fatalf("token attempts charged the limiter: %d keys", charged)
	}
	// The admin, from the same address, still applies with a valid code.
	hdlWant(t, "admin apply after the token attempts", hdlDo(t, e.handler, http.MethodPost,
		"/api/v1/machines/kid/profiles/dev/apply", e.sess, "", map[string]any{"totpCode": e.code(t), "dryRun": false}), http.StatusOK)
	if !strings.Contains(e.hostsFileText(t), "app.local") {
		t.Fatalf("apply did not reach the child: %s", e.hostsFileText(t))
	}
	if last := hdlLastEntry(t, parent); last.Op != "hosts.apply-profile" || last.Who != "admin" || last.Result != "ok" {
		t.Fatalf("apply entry %+v", last)
	}
}

// D11: tag writes and template create/update/delete are session-only; a
// profiles:write token still pushes a template and runs a fan-out.
func TestHdlSessionOnlyWritesRefuseTokens(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	parent := e.state.Dir()
	tok := hdlNewToken(t, parent, "fleet-bot", "profiles:write", "read")
	hdlWant(t, "tags (session)", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tags", e.sess, "",
		setTagsRequest{Machine: "kid", Tags: []string{"fleet"}}), http.StatusOK)
	hdlWant(t, "template (session)", hdlDo(t, e.handler, http.MethodPut, "/api/v1/templates/base", e.sess, "",
		map[string]any{"vars": map[string]any{"REGION": "eu"}}), http.StatusOK)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/tags", setTagsRequest{Machine: "kid", Tags: []string{"evil"}}},
		{http.MethodPut, "/api/v1/templates/base", map[string]any{"vars": map[string]any{"REGION": "us"}}},
		{http.MethodPut, "/api/v1/templates/other?create=1", map[string]any{"vars": map[string]any{"REGION": "us"}}},
		{http.MethodDelete, "/api/v1/templates/base", nil},
		{http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", map[string]any{"dryRun": true}},
		{http.MethodPost, "/api/v1/machines/kid/hosts/apply", map[string]any{"dryRun": true}},
		{http.MethodPost, "/api/v1/tokens", map[string]any{"name": "x", "scopes": []string{"read"}, "expires": "30d", "totp": "000000"}},
	} {
		hdlWant(t, "token "+c.method+" "+c.path, hdlDo(t, e.handler, c.method, c.path, nil, tok, c.body), http.StatusForbidden)
	}
	var tags tagsResponse
	rec := hdlDo(t, e.handler, http.MethodGet, "/api/v1/tags", nil, tok, nil)
	hdlWant(t, "tags read", rec, http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &tags); err != nil || len(tags.Tags["kid"]) != 1 || tags.Tags["kid"][0] != "fleet" {
		t.Fatalf("tags changed by a token: %v %v", tags.Tags, err)
	}
	b, err := os.ReadFile(filepath.Join(parent, "templates.json"))
	if err != nil || !strings.Contains(string(b), `"eu"`) || strings.Contains(string(b), "other") {
		t.Fatalf("templates changed by a token: %s %v", b, err)
	}
	hdlWant(t, "token push", hdlDo(t, e.handler, http.MethodPost, "/api/v1/fanout/push-template", nil, tok,
		fanoutRequest{Tags: []string{"fleet"}, Template: "base"}), http.StatusOK)
	if p, err := e.store.Get("base"); err != nil || p.Vars["REGION"] != "eu" {
		t.Fatalf("push did not reach the child: %v %v", p, err)
	}
	if last := hdlLastEntry(t, parent); last.Op != "fanout.put" || last.Who != "token:fleet-bot" {
		t.Fatalf("push entry %+v", last)
	}
}
