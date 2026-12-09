package web

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// fanoutFailEnv is a write env with kid tagged "fleet", a stored template
// "base" and a profiles:write token, for the fan-out storage fault tests.
type fanoutFailEnv struct {
	*writeEnv
	parent string
	token  string
}

// fanoutFailValue is the value of every fan-out and template here; it must
// never reach the audit log or the web log.
const fanoutFailValue = "fanout-read-fail-stored-value"

func newFanoutFailEnv(t *testing.T) *fanoutFailEnv {
	t.Helper()
	e := newWriteEnv(t, remote.RoleReadWrite)
	parent := e.state.Dir()
	hdlWant(t, "tags", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tags", e.sess, "",
		setTagsRequest{Machine: "kid", Tags: []string{"fleet"}}), http.StatusOK)
	value := fanoutFailValue
	if err := templatesFor(parent).hdlPut("base", map[string]*string{"API_URL": &value}, true); err != nil {
		t.Fatal(err)
	}
	return &fanoutFailEnv{writeEnv: e, parent: parent, token: hdlNewToken(t, parent, "fan-bot", "profiles:write")}
}

// breakFile replaces name in the parent directory with text that is not
// JSON, so every read of it fails.
func (e *fanoutFailEnv) breakFile(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.parent, name), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fanoutFailCaller is one way to call: the admin session or the token.
type fanoutFailCaller struct {
	what  string
	sess  *admin.Session
	token string
	who   string
}

func (e *fanoutFailEnv) callers() []fanoutFailCaller {
	return []fanoutFailCaller{
		{"session", e.sess, "", "admin"},
		{"token", nil, e.token, "token:fan-bot"},
	}
}

// wantFailedRead sends body to path as c and checks the answer, a generic
// 500 that names no file, and the one audit line it adds, which must equal
// want (its Ts and Who filled in here).
func (e *fanoutFailEnv) wantFailedRead(t *testing.T, c fanoutFailCaller, what, path string, body any, want auditEntry) {
	t.Helper()
	before := len(hdlAuditEntries(t, e.parent))
	rec := hdlDo(t, e.handler, http.MethodPost, path, c.sess, c.token, body)
	hdlWant(t, c.what+": "+what, rec, http.StatusInternalServerError)
	if got := hdlErrorText(t, rec); got != "internal error" || strings.Contains(rec.Body.String(), ".json") {
		t.Fatalf("%s: %s answered %s", c.what, what, rec.Body.String())
	}
	added := hdlAuditEntries(t, e.parent)[before:]
	if len(added) != 1 {
		t.Fatalf("%s: %s wrote %d audit lines, want 1: %+v", c.what, what, len(added), added)
	}
	want.Ts, want.Who = added[0].Ts, c.who
	if !reflect.DeepEqual(added[0], want) {
		t.Fatalf("%s: %s audit line %+v, want %+v", c.what, what, added[0], want)
	}
}

// wantNoValues fails when the fan-out value reached the audit log or the web
// log, or when the token reached the audit log.
func (e *fanoutFailEnv) wantNoValues(t *testing.T) {
	t.Helper()
	raw := hdlAuditRaw(t, e.parent)
	if strings.Contains(raw, fanoutFailValue) || strings.Contains(raw, e.token) || strings.Contains(e.webLog.String(), fanoutFailValue) {
		t.Fatalf("a value or the token was logged: audit %s; web log %s", raw, e.webLog.String())
	}
}

// When tags.json cannot be read, every fan-out route answers a generic 500
// and writes one "error" line like its other failed attempts: the fan-out
// op, no machine, the profile (for a push, the template), the variable name
// and the tags, attributed to the caller, with the error "internal error".
// The detail stays in the web log, and nothing reaches a machine.
func TestFanoutTagsReadFailureAudited(t *testing.T) {
	e := newFanoutFailEnv(t)
	e.breakFile(t, "tags.json")
	tags := []string{"fleet", "spare"}
	routes := []struct {
		path string
		body fanoutRequest
		want auditEntry
	}{
		{"/api/v1/fanout/use", fanoutRequest{Tags: tags, Profile: "fan", Variable: "API_URL", Value: fanoutFailValue},
			auditEntry{Op: "fanout.set", Profile: "fan", Variable: "API_URL", Tags: tags, Result: "error", Error: "internal error"}},
		{"/api/v1/fanout/unset", fanoutRequest{Tags: tags, Profile: "fan", Variable: "API_URL"},
			auditEntry{Op: "fanout.unset", Profile: "fan", Variable: "API_URL", Tags: tags, Result: "error", Error: "internal error"}},
		{"/api/v1/fanout/delete", fanoutRequest{Tags: tags, Profile: "fan"},
			auditEntry{Op: "fanout.delete", Profile: "fan", Tags: tags, Result: "error", Error: "internal error"}},
		{"/api/v1/fanout/push-template", fanoutRequest{Tags: tags, Template: "base"},
			auditEntry{Op: "fanout.put", Profile: "base", Tags: tags, Result: "error", Error: "internal error"}},
	}
	for _, c := range e.callers() {
		for _, rt := range routes {
			e.wantFailedRead(t, c, rt.path, rt.path, rt.body, rt.want)
		}
	}
	if !strings.Contains(e.webLog.String(), "tags.json") {
		t.Fatalf("the tags read failure was not logged: %s", e.webLog.String())
	}
	for _, name := range []string{"fan", "base"} {
		if _, err := e.store.Get(name); err == nil {
			t.Fatalf("profile %q reached the machine although its tags could not be read", name)
		}
	}
	e.wantNoValues(t)
}

// When templates.json cannot be read, a template push answers a generic 500
// and writes one "error" line like the unknown-template refusal: fanout.put,
// no machine, the template's name and the tags, attributed to the caller,
// with the error "internal error". A push refused for its input is still
// answered 400 before the read and writes no line.
func TestPushTemplateReadFailureAudited(t *testing.T) {
	e := newFanoutFailEnv(t)
	e.breakFile(t, "templates.json")
	tags := []string{"fleet"}
	for _, c := range e.callers() {
		e.wantFailedRead(t, c, "template push", "/api/v1/fanout/push-template", fanoutRequest{Tags: tags, Template: "base"},
			auditEntry{Op: "fanout.put", Profile: "base", Tags: tags, Result: "error", Error: "internal error"})
	}
	if !strings.Contains(e.webLog.String(), "push-template") {
		t.Fatalf("the templates read failure was not logged: %s", e.webLog.String())
	}
	before := len(hdlAuditEntries(t, e.parent))
	for what, body := range map[string]fanoutRequest{
		"no tags":       {Template: "base"},
		"invalid tag":   {Tags: []string{"-bad"}, Template: "base"},
		"no template":   {Tags: tags},
		"invalid name":  {Tags: tags, Template: "-bad"},
		"too many tags": {Tags: hdlManyTags(hdlMaxFanoutTags + 1), Template: "base"},
	} {
		hdlWant(t, what, hdlDo(t, e.handler, http.MethodPost, "/api/v1/fanout/push-template", e.sess, "", body), http.StatusBadRequest)
	}
	if got := len(hdlAuditEntries(t, e.parent)) - before; got != 0 {
		t.Fatalf("pushes refused for their input wrote %d audit lines", got)
	}
	if _, err := e.store.Get("base"); err == nil {
		t.Fatal("the template reached the machine although templates.json could not be read")
	}
	e.wantNoValues(t)
}

// hdlManyTags returns n valid, distinct tag names.
func hdlManyTags(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("t%d", i)
	}
	return out
}

// Every fan-out route refuses bad tags with the same status and the same
// bytes: no tags, an empty list, an invalid tag, too many tags (counted
// before the names are checked). A bad profile, variable or template is
// answered first, as each route checks it before the tags. None of these
// refusals is audited.
func TestFanoutTagRefusalsAnswerAlike(t *testing.T) {
	e := newFanoutFailEnv(t)
	const (
		noTags     = `{"error":"at least one tag is required"}` + "\n"
		badTag     = `{"error":"invalid tag name (use letters, digits, '.', '_' or '-', starting with a letter or digit, at most 64 characters)"}` + "\n"
		tooMany    = `{"error":"at most 16 tags"}` + "\n"
		badProfile = `{"error":"invalid profile name"}` + "\n"
		badVar     = `{"error":"invalid or missing variable name"}` + "\n"
		badTpl     = `{"error":"invalid or missing template name"}` + "\n"
	)
	tagCases := []struct {
		what string
		tags []string
		want string
	}{
		{"no tags", nil, noTags},
		{"an empty tag list", []string{}, noTags},
		{"an invalid tag", []string{"fleet", "-bad"}, badTag},
		{"a tag of 65 characters", []string{strings.Repeat("a", 65)}, badTag},
		{"too many tags", hdlManyTags(hdlMaxFanoutTags + 1), tooMany},
		{"too many tags, one invalid", append(hdlManyTags(hdlMaxFanoutTags), "-bad"), tooMany},
	}
	routes := []struct {
		path string
		body func(tags []string) map[string]any
		// first is a body with a bad name the route checks before the tags,
		// and its answer.
		first     map[string]any
		firstWant string
	}{
		{"/api/v1/fanout/use", func(tags []string) map[string]any {
			return map[string]any{"tags": tags, "profile": "fan", "variable": "API_URL", "value": fanoutFailValue}
		}, map[string]any{"profile": "-bad", "variable": "API_URL", "value": "v"}, badProfile},
		{"/api/v1/fanout/unset", func(tags []string) map[string]any {
			return map[string]any{"tags": tags, "profile": "fan", "variable": "API_URL"}
		}, map[string]any{"profile": "fan", "variable": "bad name"}, badVar},
		{"/api/v1/fanout/delete", func(tags []string) map[string]any {
			return map[string]any{"tags": tags, "profile": "fan"}
		}, map[string]any{"profile": "-bad"}, badProfile},
		{"/api/v1/fanout/push-template", func(tags []string) map[string]any {
			return map[string]any{"tags": tags, "template": "base"}
		}, map[string]any{"template": "-bad"}, badTpl},
	}
	answer := func(what, path string, body map[string]any, want string) {
		t.Helper()
		rec := hdlDo(t, e.handler, http.MethodPost, path, e.sess, "", body)
		if rec.Code != http.StatusBadRequest || rec.Body.String() != want || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: %d %q (%s), want 400 %q", path, what, rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"), want)
		}
	}
	before := len(hdlAuditEntries(t, e.parent))
	for _, rt := range routes {
		for _, tc := range tagCases {
			answer(tc.what, rt.path, rt.body(tc.tags), tc.want)
			first := map[string]any{"tags": tc.tags}
			for k, v := range rt.first {
				first[k] = v
			}
			answer(tc.what+" and a bad name", rt.path, first, rt.firstWant)
		}
	}
	if got := len(hdlAuditEntries(t, e.parent)) - before; got != 0 {
		t.Fatalf("refused fan-outs wrote %d audit lines", got)
	}
}
