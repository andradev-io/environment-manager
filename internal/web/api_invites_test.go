package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

const (
	invitesPath = "/api/v1/invites"
	inviteAddr  = "hub.example:7777"
)

var inviteFP = strings.Repeat("ab", 32)

func newInviteEnv(t *testing.T) *srcEnv {
	t.Helper()
	e := newSrcEnv(t, srcOpts{})
	e.hub.SetInviteTarget(inviteAddr, inviteFP)
	return e
}

func inviteBody(name, totp string) map[string]any {
	return map[string]any{"name": name, "role": "rw", "caps": []string{"inventory"}, "expires": "15m", "totp": totp}
}

func (e *srcEnv) invite(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, http.MethodPost, invitesPath, e.newSession(t), "", body, nil)
}

func (e *srcEnv) invites(t *testing.T) listInvitesResponse {
	t.Helper()
	rec := e.do(t, http.MethodGet, invitesPath, e.sess, "", nil, nil)
	hdlWant(t, "list", rec, http.StatusOK)
	return dfDecode[listInvitesResponse](t, rec)
}

// An invite made in the panel is one a machine can join with, carries the
// hub's own address and certificate, and is spent by the join.
func TestInviteCreateJoinsAMachine(t *testing.T) {
	e := newInviteEnv(t)
	body := inviteBody(" laptop ", e.code(t))
	body["role"], body["caps"] = "ro", []string{"inventory", "hosts", "inventory"}
	rec := e.invite(t, body)
	hdlWant(t, "create", rec, http.StatusCreated)
	res := dfDecode[createInviteResponse](t, rec)
	jc, err := remote.DecodeJoinCode(res.Code)
	if err != nil {
		t.Fatal(err)
	}
	if jc.Addr != inviteAddr || jc.FP != inviteFP || jc.Name != "laptop" {
		t.Fatalf("join code: addr %q, name %q, pinned certificate right: %v", jc.Addr, jc.Name, jc.FP == inviteFP)
	}
	if left := time.Until(time.Unix(jc.Exp, 0)); left < 13*time.Minute || left > 15*time.Minute {
		t.Fatalf("the code is good for %s", left)
	}
	if v := res.Invite; v.Name != "laptop" || v.Role != "ro" || !slices.Equal(v.Caps, []string{"hosts", "inventory"}) {
		t.Fatalf("invite %+v", v)
	}
	l := e.invites(t)
	if len(l.Invites) != 1 || l.Invites[0].Name != "laptop" || l.Address != inviteAddr || l.AddressError != "" || l.Loopback {
		t.Fatalf("list %+v", l)
	}

	agent, _, err := e.state.Enroll(jc.Secret, "")
	if err != nil {
		t.Fatal(err)
	}
	if agent.Name != "laptop" || agent.Role != remote.RoleReadOnly || !remote.HasCap(agent.Caps, remote.CapHosts) || !remote.HasCap(agent.Caps, remote.CapInventory) {
		t.Fatalf("enrolled %+v", agent)
	}
	if n := len(e.invites(t).Invites); n != 0 {
		t.Fatalf("%d invites are left after the join", n)
	}
}

// The code and its secret are in the create answer only: not in the list, the
// audit log, the hub's logs or any file of the parent folder.
func TestInviteCodeIsShownOnce(t *testing.T) {
	e := newInviteEnv(t)
	rec := e.invite(t, inviteBody("laptop", e.code(t)))
	hdlWant(t, "create", rec, http.StatusCreated)
	code := dfDecode[createInviteResponse](t, rec).Code
	jc, err := remote.DecodeJoinCode(code)
	if err != nil {
		t.Fatal(err)
	}
	le := hdlLastEntry(t, e.dir)
	if le.Op != "invites.create" || le.Target != "laptop" || le.Role != "rw" || !slices.Equal(le.Grants, []string{"inventory"}) || le.Result != "ok" {
		t.Fatalf("audit %+v", le)
	}
	places := map[string]string{
		"list":    e.do(t, http.MethodGet, invitesPath, e.sess, "", nil, nil).Body.String(),
		"web log": e.webLog.String(),
		"hub log": e.hubLog.String(),
	}
	err = filepath.WalkDir(e.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		places[filepath.Base(p)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for where, text := range places {
		if strings.Contains(text, code) || strings.Contains(text, jc.Secret) {
			t.Errorf("the code or its secret is in %s", where)
		}
	}
	if strings.Contains(places["list"], "ecret") {
		t.Errorf("the list has a secret field: %s", places["list"])
	}
}

// A repeat with the same Idempotency-Key makes no second invite and gets no
// code back.
func TestInviteCreateIsNeverReplayed(t *testing.T) {
	e := newInviteEnv(t)
	body := inviteBody("laptop", e.code(t))
	key := map[string]string{"Idempotency-Key": "invite-1"}
	sess := e.newSession(t)
	first := e.do(t, http.MethodPost, invitesPath, sess, "", body, key)
	hdlWant(t, "create", first, http.StatusCreated)
	again := e.do(t, http.MethodPost, invitesPath, sess, "", body, key)
	hdlWant(t, "repeat", again, http.StatusConflict)
	if strings.Contains(again.Body.String(), dfDecode[createInviteResponse](t, first).Code) {
		t.Fatal("the repeat answered the code")
	}
	if n := len(e.invites(t).Invites); n != 1 {
		t.Fatalf("%d invites", n)
	}
}

// Input the hub refuses answers before the code is checked: the same code
// still works afterwards.
func TestInviteRefusalsKeepTheCode(t *testing.T) {
	e := newInviteEnv(t)
	hdlWant(t, "first", e.invite(t, inviteBody("taken", e.code(t))), http.StatusCreated)
	code := e.code(t)
	for _, c := range []struct {
		what   string
		change map[string]any
		status int
		text   string
	}{
		{"no name", map[string]any{"name": " "}, http.StatusBadRequest, inviteTextName},
		{"bad name", map[string]any{"name": "a b"}, http.StatusBadRequest, inviteTextName},
		{"no role", map[string]any{"role": ""}, http.StatusBadRequest, inviteTextRole},
		{"unknown role", map[string]any{"role": "admin"}, http.StatusBadRequest, inviteTextRole},
		{"a grant only the machine gives", map[string]any{"caps": []string{"dotfiles"}}, http.StatusBadRequest, inviteTextCaps},
		{"packages", map[string]any{"caps": []string{"inventory", "packages"}}, http.StatusBadRequest, inviteTextCaps},
		{"no expiry", map[string]any{"expires": ""}, http.StatusBadRequest, inviteTextExpires},
		{"zero expiry", map[string]any{"expires": "0s"}, http.StatusBadRequest, inviteTextExpires},
		{"negative expiry", map[string]any{"expires": "-15m"}, http.StatusBadRequest, inviteTextExpires},
		{"long expiry", map[string]any{"expires": "24h1s"}, http.StatusBadRequest, inviteTextExpires},
		{"an address", map[string]any{"address": "evil.example:1"}, http.StatusBadRequest, ""},
		{"enrolled name", map[string]any{"name": "kid"}, http.StatusConflict, inviteTextTaken},
		{"invited name", map[string]any{"name": "taken"}, http.StatusConflict, inviteTextPending},
	} {
		body := inviteBody("laptop", code)
		for k, v := range c.change {
			body[k] = v
		}
		rec := e.invite(t, body)
		hdlWant(t, c.what, rec, c.status)
		if got := savedErr(t, rec); c.text != "" && got != c.text {
			t.Errorf("%s: %q", c.what, got)
		}
	}
	hdlWant(t, "the code still works", e.invite(t, inviteBody("laptop", code)), http.StatusCreated)
}

func TestInviteNeedsATOTPCode(t *testing.T) {
	e := newInviteEnv(t)
	hdlWant(t, "no code", e.invite(t, inviteBody("laptop", "")), http.StatusBadRequest)
	hdlWant(t, "wrong code", e.invite(t, inviteBody("laptop", coreWrongTOTP(t, e.secret))), http.StatusUnauthorized)
	if n := len(e.invites(t).Invites); n != 0 {
		t.Fatalf("%d invites were made", n)
	}
	code := e.code(t)
	hdlWant(t, "right code", e.invite(t, inviteBody("laptop", code)), http.StatusCreated)
	hdlWant(t, "the same code again", e.invite(t, inviteBody("laptop2", code)), http.StatusUnauthorized)
}

// The invite list is bounded, and cancelling one makes room.
func TestInviteLimitAndCancel(t *testing.T) {
	e := newInviteEnv(t)
	var secret string
	for i := range maxPanelInvites {
		s, _, err := e.state.CreateInvite(fmt.Sprintf("m%d", i), remote.RoleReadWrite, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			secret = s
		}
	}
	rec := e.invite(t, inviteBody("laptop", e.code(t)))
	hdlWant(t, "over the limit", rec, http.StatusConflict)
	if got := savedErr(t, rec); got != inviteTextFull {
		t.Fatalf("%q", got)
	}
	cancel := func(name string) *httptest.ResponseRecorder {
		return e.do(t, http.MethodDelete, invitesPath+"/"+name, e.sess, "", nil, nil)
	}
	hdlWant(t, "cancel", cancel("m0"), http.StatusOK)
	if le := hdlLastEntry(t, e.dir); le.Op != "invites.cancel" || le.Target != "m0" || le.Result != "ok" {
		t.Fatalf("audit %+v", le)
	}
	if _, _, err := e.state.Enroll(secret, ""); err == nil {
		t.Fatal("a machine joined with a cancelled code")
	}
	hdlWant(t, "cancel again", cancel("m0"), http.StatusNotFound)
	hdlWant(t, "bad name", cancel("-bad"), http.StatusBadRequest)
	hdlWant(t, "room again", e.invite(t, inviteBody("laptop", e.code(t))), http.StatusCreated)
}

// Without an address a machine can dial the panel says what to do and makes
// no invite.
func TestInviteNeedsAnAddress(t *testing.T) {
	e := newInviteEnv(t)
	for _, addr := range []string{"0.0.0.0:7777", "[::]:7777", ""} {
		e.hub.SetInviteTarget(addr, inviteFP)
		l := e.invites(t)
		if l.Address != "" || !strings.Contains(l.AddressError, "--addr-public") {
			t.Fatalf("%q: %+v", addr, l)
		}
		rec := e.invite(t, inviteBody("laptop", e.code(t)))
		hdlWant(t, "create with "+addr, rec, http.StatusConflict)
		if got := savedErr(t, rec); got != l.AddressError {
			t.Fatalf("%q: %q", addr, got)
		}
	}
	e.hub.SetInviteTarget("127.0.0.1:7777", inviteFP)
	if l := e.invites(t); !l.Loopback || l.Address != "127.0.0.1:7777" {
		t.Fatalf("loopback: %+v", l)
	}
}

// No API token may list, make or cancel an invite, whatever its scopes, and
// neither may a request without a session or a CSRF header.
func TestInvitesAreForSessionsOnly(t *testing.T) {
	e := newInviteEnv(t)
	if _, _, err := e.state.CreateInvite("open", remote.RoleReadWrite, time.Hour); err != nil {
		t.Fatal(err)
	}
	plain, _, err := admin.CreateToken(e.dir, "all", []string{"read", "profiles:write", "hosts:write", "dotfiles:write", "packages:request", "webhooks:admin"}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, invitesPath}, {http.MethodPost, invitesPath}, {http.MethodDelete, invitesPath + "/open"},
	} {
		var body any
		if c.method == http.MethodPost {
			body = inviteBody("laptop", e.code(t))
		}
		hdlWant(t, "token "+c.method, e.do(t, c.method, c.path, nil, plain, body, nil), http.StatusForbidden)
		hdlWant(t, "nobody "+c.method, e.do(t, c.method, c.path, nil, "", body, nil), http.StatusUnauthorized)
		if c.method == http.MethodGet {
			continue
		}
		r := dfRequest(t, c.method, c.path, e.sess, "", body, nil)
		r.Header.Del("X-CSRF-Token")
		hdlWant(t, "no CSRF header "+c.method, e.serve(r), http.StatusForbidden)
	}
	if l := e.invites(t); len(l.Invites) != 1 || l.Invites[0].Name != "open" {
		t.Fatalf("invites %+v", l.Invites)
	}
}
