package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// A subscription create without events is a 400 whose text names every
// valid event, in the order of webhooks.Events, and arrives whole (the
// answer bound, not the audit bound); like every validation 400 of the
// route, it writes no audit line.
func TestWebhookNoEventsAnswerListsEveryEvent(t *testing.T) {
	e := hdlNewHookEnv(t, nil)
	const prefix = "webhooks: at least one event is required (valid: "
	bodies := map[string]map[string]any{
		"events left out": {"name": "ops", "url": "https://hooks.example.test/in"},
		"events null":     {"name": "ops", "url": "https://hooks.example.test/in", "events": nil},
		"events empty":    {"name": "ops", "url": "https://hooks.example.test/in", "events": []string{}},
	}
	for what, body := range bodies {
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/webhooks/subscriptions", e.sess, "", body)
		hdlWant(t, what, rec, http.StatusBadRequest)
		msg := hdlErrorText(t, rec)
		if !strings.HasPrefix(msg, prefix) || !strings.HasSuffix(msg, ")") {
			t.Fatalf("%s: answered %q, want it to start with %q and end with \")\"", what, msg, prefix)
		}
		last := -1
		for _, name := range webhooks.Events {
			i := strings.Index(msg, name)
			if i < 0 {
				t.Fatalf("%s: the answer lacks %q: %q", what, name, msg)
			}
			if i < last {
				t.Fatalf("%s: the answer names %q out of the order of webhooks.Events: %q", what, name, msg)
			}
			last = i
		}
		if msg != webhooks.ErrNoEvents.Error() {
			t.Fatalf("%s: answered %q, want the store's whole error %q", what, msg, webhooks.ErrNoEvents.Error())
		}
	}
	if raw := hdlAuditRaw(t, e.parent); raw != "" {
		t.Fatalf("a create without events was audited: %s", raw)
	}
}
