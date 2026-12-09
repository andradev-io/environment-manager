package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
)

// C10 #13: a hosts add of a critical name (localhost, broadcasthost,
// ip6-*) is refused by the hub, in the child's own words, as an unaudited
// 400: it is never relayed, so an offline machine answers 400 too (not 409)
// and no audit line or webhook event follows input the child always refuses.
func TestC10csHostsAddRefusesCriticalNames(t *testing.T) {
	e := newC10csEnv(t)
	tok := hdlNewToken(t, e.parent, "hosts-bot", "hosts:write")
	before := e.hostsText(t)
	audited := e.auditCount(t)
	for _, names := range [][]string{
		{"localhost"},
		{"LocalHost"},
		{"localhost.localdomain"},
		{"broadcasthost"},
		{"ip6-allnodes"},
		{"ok.local", "ip6-localhost"},
	} {
		// The hub answers in the child's words for the same input.
		want := c10csCriticalRefusal(t, names)
		for _, machine := range []string{"kid", "sleepy"} {
			for _, dry := range []bool{false, true} {
				body := map[string]any{"ip": "10.0.0.9", "hostnames": names, "group": "lab", "dryRun": dry}
				what := "add " + strings.Join(names, ",") + " on " + machine
				c10csWant(t, what+" (session)", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/"+machine+"/hosts", e.sess, "", body),
					http.StatusBadRequest, want)
				c10csWant(t, what+" (token)", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/"+machine+"/hosts", nil, tok, body),
					http.StatusBadRequest, want)
			}
		}
	}
	if got := e.hostsText(t); got != before {
		t.Fatalf("a refused add changed the child's hosts file:\n%s", got)
	}
	e.c10csNoAuditSince(t, "critical names", audited)
	// An ordinary name still goes through.
	hdlWant(t, "add an ordinary name", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", nil, tok,
		map[string]any{"ip": "10.0.0.9", "hostnames": []string{"ok.local"}, "group": "lab"}), http.StatusOK)
	if !strings.Contains(e.hostsText(t), "10.0.0.9 ok.local") {
		t.Fatalf("hosts file after the ordinary add:\n%s", e.hostsText(t))
	}
}

// C10 #13: a hosts remove naming a profile group ("profile:<name>") is
// refused by the hub with hosts.CheckGroup's text, as an unaudited 400 that
// is never relayed (the child's doc.Remove refuses it the same way). A user
// group or no group still removes; an invalid group name is still 400.
func TestC10csHostsRemoveRefusesProfileGroups(t *testing.T) {
	e := newC10csEnv(t)
	if err := e.store.SetHost("dev", "10.0.0.1", "app.local"); err != nil {
		t.Fatal(err)
	}
	if _, err := hostsapply.Apply(e.store, e.hosts, "dev", false); err != nil {
		t.Fatal(err)
	}
	tok := hdlNewToken(t, e.parent, "hosts-bot", "hosts:write")
	hdlWant(t, "add a user entry", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/hosts", nil, tok,
		map[string]any{"ip": "10.0.0.5", "hostnames": []string{"lab.local"}, "group": "lab"}), http.StatusOK)
	before := e.hostsText(t)
	audited := e.auditCount(t)
	_, checkErr := hosts.CheckGroup("profile:dev")
	if checkErr == nil {
		t.Fatal("hosts.CheckGroup accepts a profile group")
	}
	for _, machine := range []string{"kid", "sleepy"} {
		for _, dry := range []bool{false, true} {
			body := map[string]any{"group": "profile:dev", "dryRun": dry}
			what := "remove from the profile group on " + machine
			c10csWant(t, what+" (session)", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/"+machine+"/hosts/app.local", e.sess, "", body),
				http.StatusBadRequest, checkErr.Error())
			c10csWant(t, what+" (token)", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/"+machine+"/hosts/app.local", nil, tok, body),
				http.StatusBadRequest, checkErr.Error())
		}
	}
	c10csWant(t, "invalid group name", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/kid/hosts/lab.local", nil, tok,
		map[string]any{"group": "bad name!"}), http.StatusBadRequest, "invalid group name")
	if got := e.hostsText(t); got != before {
		t.Fatalf("a refused remove changed the child's hosts file:\n%s", got)
	}
	e.c10csNoAuditSince(t, "profile group removes", audited)
	// A remove from every user group leaves the profile's group alone.
	hdlWant(t, "remove from every user group", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/kid/hosts/lab.local", nil, tok,
		map[string]any{}), http.StatusOK)
	after := e.hostsText(t)
	if strings.Contains(after, "lab.local") || !strings.Contains(after, "10.0.0.1 app.local") {
		t.Fatalf("hosts file after the user remove:\n%s", after)
	}
}
