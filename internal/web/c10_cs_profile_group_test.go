package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
)

// C10 #11: the group toggle cannot switch an applied profile's hosts group
// ("profile:<name>") off or on. That has the effect of hosts unapply and
// apply, which are session-only and re-ask TOTP, while the toggle is open
// to a hosts:write token and asks no code. The hub refuses a profile group
// with hosts.CheckGroup's text (400) before anything is relayed: nothing
// changes on the child and nothing is audited. User groups still toggle.
func TestC10csGroupToggleRefusesProfileGroups(t *testing.T) {
	e := newC10csEnv(t)
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
	// The child applies its own profile, as `envmgr hosts apply dev` would.
	if _, err := hostsapply.Apply(e.store, e.hosts, "dev", false); err != nil {
		t.Fatal(err)
	}
	hdlWant(t, "add a user group", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", e.sess, "",
		map[string]any{"ip": "10.0.0.5", "hostnames": []string{"lab.local"}, "group": "lab"}), http.StatusOK)
	before := e.hostsText(t)
	if !strings.Contains(before, "# group: profile:dev\n10.0.0.1 app.local") {
		t.Fatalf("the profile group is not applied on the child: %s", before)
	}
	audited := e.auditCount(t)
	_, checkErr := hosts.CheckGroup("profile:dev")
	if checkErr == nil {
		t.Fatal("hosts.CheckGroup accepts a profile group")
	}
	want := checkErr.Error()
	tok := hdlNewToken(t, e.parent, "hosts-bot", "hosts:write")

	for _, c := range []struct {
		what, path string
		token      string
		body       map[string]any
	}{
		{"token disables the applied profile's group", "/api/v1/machines/kid/hosts/profile:dev/enabled", tok, map[string]any{"enable": false}},
		{"token, group escaped as the panel sends it", "/api/v1/machines/kid/hosts/profile%3Adev/enabled", tok, map[string]any{"enable": false}},
		{"token enables it", "/api/v1/machines/kid/hosts/profile:dev/enabled", tok, map[string]any{"enable": true}},
		{"token dry run", "/api/v1/machines/kid/hosts/profile:dev/enabled", tok, map[string]any{"enable": false, "dryRun": true}},
		{"session without TOTP", "/api/v1/machines/kid/hosts/profile:dev/enabled", "", map[string]any{"enable": false}},
		{"session dry run", "/api/v1/machines/kid/hosts/profile:dev/enabled", "", map[string]any{"enable": false, "dryRun": true}},
		{"another profile's group", "/api/v1/machines/kid/hosts/profile:prod/enabled", tok, map[string]any{"enable": false}},
		{"a machine the hub does not know", "/api/v1/machines/ghost/hosts/profile:dev/enabled", tok, map[string]any{"enable": false}},
	} {
		sess := e.sess
		if c.token != "" {
			sess = nil
		}
		rec := hdlDo(t, e.handler, http.MethodPost, c.path, sess, c.token, c.body)
		wantText := want
		if strings.Contains(c.path, "profile:prod") {
			_, err := hosts.CheckGroup("profile:prod")
			wantText = err.Error()
		}
		c10csWant(t, c.what, rec, http.StatusBadRequest, wantText)
	}
	c10csWant(t, "invalid group name", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts/bad%20name!/enabled", nil, tok,
		map[string]any{"enable": false}), http.StatusBadRequest, "invalid group name")

	if got := e.hostsText(t); got != before {
		t.Fatalf("a refused toggle changed the child's hosts file:\nbefore:\n%s\nafter:\n%s", before, got)
	}
	st, err := hostsapply.ReadState(e.store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Profile != "dev" {
		t.Fatalf("the child's applied state changed: %+v", st)
	}
	e.c10csNoAuditSince(t, "refused toggles", audited)

	// A user group still toggles with the token, and the profile's group
	// stays as it was.
	hdlWant(t, "token disables a user group", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts/lab/enabled", nil, tok,
		map[string]any{"enable": false}), http.StatusOK)
	after := e.hostsText(t)
	if !strings.Contains(after, "# group: lab (disabled)") || !strings.Contains(after, "# group: profile:dev\n10.0.0.1 app.local") {
		t.Fatalf("hosts file after the user group toggle:\n%s", after)
	}
	if last := hdlLastEntry(t, e.parent); last.Op != "hosts.group.disable" || last.Group != "lab" || last.Result != "ok" || last.Who != "token:hosts-bot" {
		t.Fatalf("user group toggle entry %+v", last)
	}
}
