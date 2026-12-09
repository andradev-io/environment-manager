package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// C10 #24: a hosts job the child refuses is audited with a fixed reason
// chosen by the refusal's code, never the child's text, which can quote an
// entry's IP or a whole hosts line (no audit line carries the IP of a hosts
// entry). The answer keeps the child's bounded text. Before the fix the
// audit line of a hosts add refused for one hostname too many held
// "too many hostnames for <ip> ...".
func TestC10cwHostsRefusalAuditedWithoutChildText(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	const ip = "10.20.30.40"
	add := func(hostnames ...string) *httptest.ResponseRecorder {
		return hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", e.sess, "",
			map[string]any{"ip": ip, "hostnames": hostnames, "group": "lab"})
	}
	names := make([]string, hosts.MaxHostnamesPerEntry)
	for i := range names {
		names[i] = fmt.Sprintf("c10cw-%02d.local", i)
	}
	hdlWant(t, "filling the entry", add(names...), http.StatusOK)
	rec := add("c10cw-extra.local")
	hdlWant(t, "one hostname too many", rec, http.StatusBadRequest)
	if got := hdlErrorText(t, rec); !strings.Contains(got, "too many hostnames") {
		t.Fatalf("the answer lost the child's text: %q", got)
	}
	want := func(what, op, reason string) {
		t.Helper()
		last := hdlLastEntry(t, e.state.Dir())
		if last.Op != op || last.Result != "error" || last.Error != reason {
			// The entry is not printed: before the fix its error held the IP.
			t.Fatalf("%s: audit entry op %s, result %s, error is %q: %v", what, last.Op, last.Result, reason, last.Error == reason)
		}
		if strings.Contains(hdlAuditRaw(t, e.state.Dir()), ip) {
			t.Fatalf("%s: an audit line holds the entry's IP", what)
		}
	}
	want("one hostname too many", "hosts.add", "refused by the machine")

	// A refusal with a code gets that code's fixed reason.
	if err := e.store.SetSecret("refs", "TOKEN", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}); err != nil {
		t.Fatal(err)
	}
	e.freshSession(t)
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/profiles/refs/apply", e.sess, "",
		map[string]any{"totpCode": e.code(t)})
	hdlWant(t, "applying a profile with references", rec, http.StatusBadRequest)
	if got := hdlErrorText(t, rec); !strings.Contains(got, `profile "refs" has secret references`) {
		t.Fatalf("the answer lost the child's text: %q", got)
	}
	want("applying a profile with references", "hosts.apply-profile", "profile has secret references or cannot be read")

	e.freshSession(t)
	rec = hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/profiles/nosuch/apply", e.sess, "",
		map[string]any{"totpCode": e.code(t)})
	hdlWant(t, "applying an unknown profile", rec, http.StatusNotFound)
	want("applying an unknown profile", "hosts.apply-profile", "not found on the machine")
}
