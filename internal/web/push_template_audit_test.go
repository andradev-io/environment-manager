package web

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// An unknown template on POST /api/v1/fanout/push-template is an attempt
// that failed, audited like the other refusals of a missing object
// (templates.delete, tokens.revoke): 404 and one "error" line with the
// fanout.put op, no machine, the template's name and the tags, attributed
// to the caller, and nothing reaches a machine. A request refused for its
// input (no tags, an invalid tag, too many tags) is answered 400 before the
// lookup and writes no line, whether its template exists or not.
func TestPushUnknownTemplateAudited(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	parent := e.state.Dir()
	tok := hdlNewToken(t, parent, "pusher", "profiles:write")
	hdlWant(t, "tags", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tags", e.sess, "",
		setTagsRequest{Machine: "kid", Tags: []string{"fleet"}}), http.StatusOK)
	value := "push-template-stored-value"
	if err := templatesFor(parent).hdlPut("base", map[string]*string{"API_URL": &value}, true); err != nil {
		t.Fatal(err)
	}

	before := len(hdlAuditEntries(t, parent))
	callers := []struct {
		what  string
		sess  *admin.Session
		token string
		who   string
	}{
		{"session", e.sess, "", "admin"},
		{"token", nil, tok, "token:pusher"},
	}
	tags := []string{"fleet", "spare"}
	for _, c := range callers {
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/fanout/push-template", c.sess, c.token,
			fanoutRequest{Tags: tags, Template: "ghost"})
		hdlWant(t, c.what+": unknown template", rec, http.StatusNotFound)
		if got := hdlErrorText(t, rec); got != "template not found" {
			t.Fatalf("%s: error %q", c.what, got)
		}
		last := hdlLastEntry(t, parent)
		want := auditEntry{Ts: last.Ts, Who: c.who, Op: "fanout.put", Profile: "ghost", Tags: tags, Result: "error", Error: "template not found"}
		if !reflect.DeepEqual(last, want) {
			t.Fatalf("%s: audit line %+v, want %+v", c.what, last, want)
		}
	}
	if got := len(hdlAuditEntries(t, parent)) - before; got != len(callers) {
		t.Fatalf("%d audit lines for %d refusals", got, len(callers))
	}
	if _, err := e.store.Get("ghost"); err == nil {
		t.Fatal("an unknown template reached the machine")
	}

	tooMany := make([]string, hdlMaxFanoutTags+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("t%d", i)
	}
	before = len(hdlAuditEntries(t, parent))
	refusals := []struct {
		what string
		body fanoutRequest
		text string
	}{
		{"no tags", fanoutRequest{Template: "ghost"}, "at least one tag is required"},
		{"no tags, stored template", fanoutRequest{Template: "base"}, "at least one tag is required"},
		{"invalid tag", fanoutRequest{Tags: []string{"-bad"}, Template: "ghost"}, "invalid tag name"},
		{"too many tags", fanoutRequest{Tags: tooMany, Template: "ghost"}, fmt.Sprintf("at most %d tags", hdlMaxFanoutTags)},
	}
	for _, c := range refusals {
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/fanout/push-template", e.sess, "", c.body)
		hdlWant(t, c.what, rec, http.StatusBadRequest)
		if got := hdlErrorText(t, rec); !strings.HasPrefix(got, c.text) {
			t.Fatalf("%s: error %q, want it to start with %q", c.what, got, c.text)
		}
	}
	if got := len(hdlAuditEntries(t, parent)) - before; got != 0 {
		t.Fatalf("requests refused for their input wrote %d audit lines", got)
	}

	raw := hdlAuditRaw(t, parent)
	if strings.Contains(raw, value) || strings.Contains(raw, tok) {
		t.Fatalf("audit holds the template value or the token: %s", raw)
	}
}
