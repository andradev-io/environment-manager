package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// f5DeleteToken removes name's record from dir's tokens.json by hand (a
// token deleted outside `envmgr parent token revoke`).
func f5DeleteToken(t *testing.T, dir, name string) {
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
	kept := list[:0]
	for _, r := range list {
		if r.Name != name {
			kept = append(kept, r)
		}
	}
	if len(kept) == len(list) {
		t.Fatalf("no stored token %q", name)
	}
	if b, err = json.Marshal(kept); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// f5OtherAdminToken makes tok one of an admin that is gone (admin-creds.json
// was removed and a new admin made without --force).
func f5OtherAdminToken(t *testing.T, dir, tok string) {
	t.Helper()
	path := filepath.Join(dir, "tokens.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range list {
		if r["name"] == tok {
			r["adminId"], found = strings.Repeat("0", 32), true
		}
	}
	if !found {
		t.Fatalf("no token %s", tok)
	}
	if b, err = json.Marshal(list); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Group 5 and section 6 (decision 3, tokens only draft): a held draft whose
// drafting token was revoked, expired or deleted answers 409 request_final
// on send, with no list or get in between to close it first: the send's
// own check of the token list refuses it before the TOTP code is spent,
// nothing reaches the machine, and the draft is cancelled (token_revoked)
// afterwards. A draft of a token that is still alive is sent as usual.
func TestF5SendDraftOfAGoneToken(t *testing.T) {
	for _, c := range []struct {
		name string
		gone func(t *testing.T, e *pkgEnv, tok string)
	}{
		{"revoked", func(t *testing.T, e *pkgEnv, tok string) {
			if rec := e.do(t, http.MethodDelete, "/api/v1/tokens/"+tok, e.sess, "", nil, nil); rec.Code != http.StatusOK {
				t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
			}
		}},
		{"expired", func(t *testing.T, e *pkgEnv, tok string) { bearerExpireToken(t, e.dir, tok) }},
		{"deleted", func(t *testing.T, e *pkgEnv, tok string) { f5DeleteToken(t, e.dir, tok) }},
		{"earlier admin's", func(t *testing.T, e *pkgEnv, tok string) { f5OtherAdminToken(t, e.dir, tok) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newPkgEnv(t, remote.RoleReadWrite, true)
			gone := hdlNewToken(t, e.dir, "gone", "packages:request")
			live := hdlNewToken(t, e.dir, "live", "packages:request")
			d := f5Request(t, "draft by gone", e.draft(t, "kid", gone, map[string]any{"packageNames": []string{"ripgrep"}}), http.StatusAccepted)
			k := f5Request(t, "draft by live", e.draft(t, "kid", live, map[string]any{"packageGroups": []string{"base"}}), http.StatusAccepted)
			c.gone(t, e, "gone")

			before := len(e.audit(t))
			code := e.code(t)
			rec := e.do(t, http.MethodPost, pkgPath("kid", "requests", d.ID, "send"), e.newSession(t), "", map[string]any{"totpCode": code}, nil)
			f5WantError(t, "send the draft of a "+c.name+" token", rec, http.StatusConflict, remote.CodeRequestFinal, pkgrequest.ErrorText(remote.CodeRequestFinal))
			wantAudit(t, "refused send", e.auditSince(t, before), auditOpPackagesSend, "error", "admin", "request="+d.ID+" names=ripgrep")
			if n := e.child.count(remote.OpPackagesRequest); n != 0 {
				t.Fatalf("the draft of a %s token reached the machine: %d jobs", c.name, n)
			}
			got := f5Request(t, "get", e.do(t, http.MethodGet, pkgPath("kid", "requests", d.ID), e.sess, "", nil, nil), http.StatusOK)
			if got.State != pkgrequest.StateCancelled || got.Reason != pkgrequest.ReasonTokenRevoked {
				t.Fatalf("draft of a %s token %+v", c.name, got)
			}

			// The refusal came before the code was checked: the same code
			// sends the live token's draft.
			rec = e.do(t, http.MethodPost, pkgPath("kid", "requests", k.ID, "send"), e.newSession(t), "", map[string]any{"totpCode": code}, nil)
			sent := f5Request(t, "send the live token's draft", rec, http.StatusAccepted)
			if sent.ID != k.ID || sent.State != pkgrequest.StatePlanning || sent.RequestedBy != "token:live" {
				t.Fatalf("sent %+v", sent)
			}
			jobs := e.child.received()
			if len(jobs) != 1 || jobs[0].Args.RequestID != k.ID {
				t.Fatalf("jobs %+v", jobs)
			}
		})
	}
}

// Group 10 (audit): a create with the most and longest names a request may
// carry writes a target of at most 256 bytes that starts with the request id
// and holds only the names (cut with "..."), never anything else.
func TestF5AuditTargetIsBounded(t *testing.T) {
	e := newPkgEnv(t, remote.RoleReadWrite, true)
	names := make([]string, pkgrequest.MaxRequestNames)
	for i := range names {
		names[i] = strings.Repeat(string(rune('a'+i%26)), pkgid.MaxNameLen-2) + string(rune('a'+i/26)) + "z"
	}
	before := len(e.audit(t))
	v := f5Request(t, "create", e.create(t, "kid", map[string]any{"packageNames": names}), http.StatusAccepted)
	a := wantAudit(t, "create", e.auditSince(t, before), auditOpPackagesRequest, "ok", "admin", "")
	if len(a.Target) > 256 {
		t.Fatalf("target of %d bytes", len(a.Target))
	}
	prefix := "request=" + v.ID + " names="
	if !strings.HasPrefix(a.Target, prefix) || !strings.HasSuffix(a.Target, "...") {
		t.Fatalf("target %q", a.Target)
	}
	body := strings.TrimSuffix(strings.TrimPrefix(a.Target, prefix), "...")
	full := strings.Join(names, ",")
	if !strings.HasPrefix(full, body) {
		t.Fatalf("the target holds more than the names: %q", a.Target)
	}
	// The same bound on the token's draft and on the cancel.
	tok := hdlNewToken(t, e.dir, "ci", "packages:request")
	e2 := len(e.audit(t))
	if rep := e.report(t, pkgrequest.Report{RequestID: v.ID, Rev: 1, State: pkgrequest.StateCancelled, Reason: pkgrequest.ReasonByParent}); rep != http.StatusNoContent {
		t.Fatalf("report: %d", rep)
	}
	d := f5Request(t, "draft", e.draft(t, "kid", tok, map[string]any{"packageNames": names}), http.StatusAccepted)
	f5Request(t, "cancel", e.cancel(t, "kid", d.ID), http.StatusOK)
	entries := e.auditSince(t, e2)
	if len(entries) != 2 {
		t.Fatalf("entries %+v", entries)
	}
	for _, a := range entries {
		if len(a.Target) > 256 || !strings.HasPrefix(a.Target, "request="+d.ID+" names=") {
			t.Fatalf("entry %+v", a)
		}
	}
}
