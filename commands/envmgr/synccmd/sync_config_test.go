package synccmd_test

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"

	"github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// answeringServer answers every request with status and body.
func answeringServer(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	norm, err := configsrc.NormalizeServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return norm
}

// refusingServer is an address nothing listens on.
func refusingServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

// Done-when 2 for every failed activation of a config-server profile: the
// not-applied message with what the shell keeps and how to retry. A wrong
// key, an unknown app or a missing key must be fixed first; an unavailable
// server only needs a retry.
func TestSyncConfigServerFailuresSayNotApplied(t *testing.T) {
	const fixFirst = `Fix it, then run: eval "$(envmgr follow --shell bash)"`
	cases := []struct {
		name   string
		server func(t *testing.T) string
		noKey  bool
		reason string
		next   string
	}{
		{"401", func(t *testing.T) string { return answeringServer(t, http.StatusUnauthorized, "") }, false, "config server rejected the API key", fixFirst},
		{"404", func(t *testing.T) string { return answeringServer(t, http.StatusNotFound, "") }, false, "not found on the config server", fixFirst},
		{"500 without cache", func(t *testing.T) string { return answeringServer(t, http.StatusInternalServerError, "") }, false, "answered HTTP 500 (and there is no cached copy to fall back on)", bashFollow},
		{"refused without cache", refusingServer, false, "refused the connection (is it running?) (and there is no cached copy to fall back on)", bashFollow},
		{"no API key", func(t *testing.T) string { return "http://127.0.0.1:1" }, true, "no API key for billing/prod", fixFirst},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			budgetSelection(t)
			t.Setenv(synccmd.EnvHookTimeout, "10s") // a refused connection can take a while on Windows
			selectRemoteProd(t, c.server(t))
			if c.noKey {
				// Never the real key store: a stub that has no key.
				defer synccmd.SetSelectorHookForTest(func(s *selected.Selector) {
					s.Resolver.Key = func(string, string, string) (string, string, error) { return "", "", configsrc.ErrNoKey }
				})()
			} else {
				t.Setenv(configsrc.EnvAPIKey, "test-key")
			}
			script := fakeGopass.Use(t)
			out, errOut, err := execute("sync", "--shell", "bash")
			if err == nil || out != "" {
				t.Fatalf("err=%v stdout=%q", err, out)
			}
			msg := err.Error()
			t.Logf("%s", msg)
			for _, part := range []string{`envmgr: profile "prod" NOT applied (`, c.reason, `); this shell still has "dev". ` + c.next} {
				if !strings.Contains(msg, part) {
					t.Fatalf("%q missing in %q", part, msg)
				}
			}
			if strings.Count(msg, "envmgr follow") != 1 || strings.Contains(msg, `NOT applied (profile "prod":`) {
				t.Fatalf("message %q", msg)
			}
			if strings.Contains(msg+errOut, "test-key") || len(script.Calls()) != 0 {
				t.Fatal("key leaked or gopass ran")
			}
		})
	}
}

// A hostile config server cannot drive the terminal or forge a line of the
// hook through its error body.
func TestSyncHostileServerBodyIsSanitised(t *testing.T) {
	budgetSelection(t)
	body := "\x1b]0;owned\x07\x1b[31mteapot\r\nenvmgr: activated profile \"prod\" (machine-wide selection)\n‮"
	selectRemoteProd(t, answeringServer(t, http.StatusTeapot, body))
	t.Setenv(configsrc.EnvAPIKey, "test-key")
	fakeGopass.Use(t)
	_, errOut, err := execute("sync", "--shell", "bash")
	if err == nil {
		t.Fatal("sync succeeded")
	}
	all := errOut + err.Error()
	for _, r := range all {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			t.Fatalf("control or format character %U in %q", r, all)
		}
	}
	if strings.Count(all, "\n") != strings.Count(errOut, "\n") || strings.Contains(all, "owned") {
		t.Fatalf("output %q", all)
	}
	if !strings.HasPrefix(err.Error(), `envmgr: profile "prod" NOT applied (`) {
		t.Fatalf("message %q", err)
	}
}

// cmd keeps its own refusal: following cannot help there.
func TestSyncCmdRefusalIsUnchanged(t *testing.T) {
	budgetSelection(t)
	fakeGopass.Use(t)
	_, _, err := execute("sync", "--shell", "cmd")
	if err == nil || strings.Contains(err.Error(), "NOT applied") || !strings.Contains(err.Error(), "envmgr run prod -- <command>") {
		t.Fatalf("err = %v", err)
	}
}

// A server that echoes the API key in its error body must not get it
// printed (the tester's repro: 400 {"error":"invalid key <key>"}).
func TestSyncEchoedAPIKeyIsRedacted(t *testing.T) {
	const key = "cfs_echoed-secret-0123456789abcdef"
	budgetSelection(t)
	selectRemoteProd(t, answeringServer(t, http.StatusBadRequest, `{"error":"invalid key `+key+`"}`))
	t.Setenv(configsrc.EnvAPIKey, key)
	fakeGopass.Use(t)
	out, errOut, err := execute("sync", "--shell", "bash")
	if err == nil || out != "" {
		t.Fatalf("err=%v stdout=%q", err, out)
	}
	all := out + errOut + err.Error()
	t.Logf("%s", all)
	if strings.Contains(all, key) || strings.Contains(all, key[:12]) || !strings.Contains(all, "invalid key "+configsrc.Redacted) {
		t.Fatalf("key not redacted: %q", all)
	}
}
