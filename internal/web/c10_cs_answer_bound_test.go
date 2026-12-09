package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
)

// C10 #15: the 400 answers of the hosts routes are never audited, so their
// text gets the answer bound (hdlAnswerTextMax, 1 KiB), not the audit bound
// (256 bytes): the reason after a long quoted hostname or group reaches the
// caller. Longer texts are still cut at the answer bound.
func TestC10csHostsAnswersKeepTheReason(t *testing.T) {
	e := newC10csEnv(t)
	tok := hdlNewToken(t, e.parent, "hosts-bot", "hosts:write")
	audited := e.auditCount(t)
	long := strings.Repeat("a", 300) // over the 253-character hostname limit
	// 247 characters whose last label holds a '_'.
	badLabel := strings.Repeat(strings.Repeat("b", 60)+".", 4) + "e_f"
	longProfile := strings.Repeat("p", 64) // the longest profile name
	reason := func(err error) string {
		t.Helper()
		if err == nil {
			t.Fatal("the input was accepted")
		}
		if len(err.Error()) <= hdlAuditTextMax || len(err.Error()) > hdlAnswerTextMax {
			t.Fatalf("test input gives a %d-byte text; it must be over %d and at most %d", len(err.Error()), hdlAuditTextMax, hdlAnswerTextMax)
		}
		return err.Error()
	}
	longIP := strings.Repeat("1", 300) // not an address
	// A valid hostname of 246 characters that is critical (ip6-*).
	longCritical := "ip6-" + strings.Repeat("c", 59) + "." + strings.Repeat(strings.Repeat("d", 60)+".", 2) + strings.Repeat("e", 60)
	if _, err := hosts.ValidHostname(longCritical); err != nil || !hosts.IsCritical(longCritical) {
		t.Fatalf("fixture: %d-character name is not a valid critical name: %v", len(longCritical), err)
	}
	_, errIP := hosts.ParseIP(longIP)
	errCritical := errors.New(c10csCriticalRefusal(t, []string{longCritical}))
	_, errLong := hosts.ValidHostname(long)
	_, errLabel := hosts.ValidHostname(badLabel)
	_, errGroup := hosts.CheckGroup("profile:" + longProfile)
	for _, c := range []struct {
		what, method, path string
		body               map[string]any
		want               string
	}{
		{"add with a 300-character IP", http.MethodPost, "/api/v1/machines/kid/hosts",
			map[string]any{"ip": longIP, "hostnames": []string{"ok.local"}}, reason(errIP)},
		{"add a long critical name", http.MethodPost, "/api/v1/machines/kid/hosts",
			map[string]any{"ip": "10.0.0.9", "hostnames": []string{"ok.local", longCritical}}, reason(errCritical)},
		{"add a 300-character hostname", http.MethodPost, "/api/v1/machines/kid/hosts",
			map[string]any{"ip": "10.0.0.9", "hostnames": []string{long}}, reason(errLong)},
		{"add a hostname with a bad label", http.MethodPost, "/api/v1/machines/kid/hosts",
			map[string]any{"ip": "10.0.0.9", "hostnames": []string{"ok.local", badLabel}}, reason(errLabel)},
		{"add to a long profile's group", http.MethodPost, "/api/v1/machines/kid/hosts",
			map[string]any{"ip": "10.0.0.9", "hostnames": []string{"ok.local"}, "group": "profile:" + longProfile}, reason(errGroup)},
		{"remove a 300-character hostname", http.MethodDelete, "/api/v1/machines/kid/hosts/" + long,
			map[string]any{}, reason(errLong)},
		{"remove from a long profile's group", http.MethodDelete, "/api/v1/machines/kid/hosts/ok.local",
			map[string]any{"group": "profile:" + longProfile}, reason(errGroup)},
		{"toggle a long profile's group", http.MethodPost, "/api/v1/machines/kid/hosts/" + url.PathEscape("profile:"+longProfile) + "/enabled",
			map[string]any{"enable": false}, reason(errGroup)},
	} {
		rec := hdlDo(t, e.handler, c.method, c.path, nil, tok, c.body)
		c10csWant(t, c.what, rec, http.StatusBadRequest, c.want)
	}
	e.c10csNoAuditSince(t, "hosts 400 answers", audited)

	// Over the answer bound the text is cut on a rune boundary and ends in
	// "...", like every other bounded answer.
	huge := strings.Repeat("x", 3*hdlAnswerTextMax)
	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", nil, tok,
		map[string]any{"ip": "10.0.0.9", "hostnames": []string{huge}})
	hdlWant(t, "a 3 KiB hostname", rec, http.StatusBadRequest)
	if got := hdlErrorText(t, rec); len(got) != hdlAnswerTextMax || !strings.HasSuffix(got, "...") {
		t.Fatalf("a 3 KiB hostname answered %d bytes ending %q", len(got), got[max(0, len(got)-8):])
	}
}
