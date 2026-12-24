package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// hdlTemplateVars returns the stored variables of template name (nil when
// the template does not exist).
func hdlTemplateVars(t *testing.T, parent, name string) map[string]string {
	t.Helper()
	m, err := templatesFor(parent).list()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := m[name]
	if !ok {
		return nil
	}
	return entry.Vars
}

// PUT /api/v1/templates/{name}: a null value keeps the stored value (400
// when there is none to keep), "?create=1" refuses an existing template
// with 409, an omitted variable is dropped, and no value is ever echoed by
// a response, the listing or the audit log.
func TestHdlTemplatePutNullKeepsAndCreateConflict(t *testing.T) {
	const v1, v2, v3 = "hdl-tpl-value-one", "hdl-tpl-value-two", "hdl-tpl-value-three"
	e := newPhaseCEnv(t)
	var bodies strings.Builder
	put := func(what, path string, vars map[string]any, want int) {
		t.Helper()
		rec := e.req(t, http.MethodPut, path, authFull, map[string]any{"vars": vars})
		bodies.WriteString(rec.Body.String())
		hdlWant(t, what, rec, want)
	}
	same := func(what string, want map[string]string) {
		t.Helper()
		got := hdlTemplateVars(t, e.parent, "base")
		if len(got) != len(want) {
			t.Fatalf("%s: stored %v, want %v", what, got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("%s: stored %v, want %v", what, got, want)
			}
		}
	}

	put("create", "/api/v1/templates/base?create=1", map[string]any{"A": v1, "B": v2}, http.StatusOK)
	put("create an existing template", "/api/v1/templates/base?create=1", map[string]any{"A": "other"}, http.StatusConflict)
	same("after the refused create", map[string]string{"A": v1, "B": v2})

	put("null keeps A", "/api/v1/templates/base", map[string]any{"A": nil, "B": v3}, http.StatusOK)
	same("after null keeps", map[string]string{"A": v1, "B": v3})

	put("null with nothing stored", "/api/v1/templates/base", map[string]any{"A": nil, "C": nil}, http.StatusBadRequest)
	same("after the refused null", map[string]string{"A": v1, "B": v3})

	put("null on an unknown template", "/api/v1/templates/ghost", map[string]any{"A": nil}, http.StatusBadRequest)
	put("create with a null value", "/api/v1/templates/ghost?create=1", map[string]any{"A": nil}, http.StatusBadRequest)
	if got := hdlTemplateVars(t, e.parent, "ghost"); got != nil {
		t.Fatalf("a refused put created the template: %v", got)
	}

	put("omitted variable dropped", "/api/v1/templates/base", map[string]any{"A": nil}, http.StatusOK)
	same("after the omitted variable", map[string]string{"A": v1})

	rec := e.req(t, http.MethodGet, "/api/v1/templates", authFull, nil)
	hdlWant(t, "list", rec, http.StatusOK)
	bodies.WriteString(rec.Body.String())
	for name, text := range map[string]string{"responses": bodies.String(), "audit": hdlAuditRaw(t, e.parent)} {
		for _, v := range []string{v1, v2, v3} {
			if strings.Contains(text, v) {
				t.Fatalf("a template value reached the %s", name)
			}
		}
	}
	var got []string
	for _, en := range hdlAuditEntries(t, e.parent) {
		got = append(got, en.Op+"/"+en.Target+"/"+en.Result)
	}
	want := []string{
		"templates.create/base/ok", "templates.create/base/error", "templates.put/base/ok",
		"templates.put/base/error", "templates.put/ghost/error", "templates.create/ghost/error",
		"templates.put/base/ok",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("template audit\n got %v\nwant %v", got, want)
	}
}

// Every machine object carries "caps", [] for a machine with no grant.
func TestHdlMachineCapsAlwaysPresent(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	inv, _, err := e.state.CreateInvite("bare", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.state.Enroll(inv, ""); err != nil {
		t.Fatal(err)
	}
	tok := hdlNewToken(t, e.state.Dir(), "reader", "read")
	for _, auth := range []struct {
		what  string
		sess  *admin.Session
		token string
	}{{"session", e.sess, ""}, {"token", nil, tok}} {
		rec := hdlDo(t, e.handler, http.MethodGet, "/api/v1/machines", auth.sess, auth.token, nil)
		hdlWant(t, auth.what+" list", rec, http.StatusOK)
		var list struct {
			Machines []map[string]json.RawMessage `json:"machines"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range list.Machines {
			caps, ok := m["caps"]
			if !ok {
				t.Fatalf("%s: machine without caps: %s", auth.what, rec.Body.String())
			}
			if string(m["name"]) == `"bare"` {
				found = true
				if string(caps) != "[]" {
					t.Fatalf("%s: caps of a machine with no grant: %s", auth.what, caps)
				}
			}
		}
		if !found {
			t.Fatalf("%s: bare not listed: %s", auth.what, rec.Body.String())
		}
		rec = hdlDo(t, e.handler, http.MethodGet, "/api/v1/machines/bare", auth.sess, auth.token, nil)
		hdlWant(t, auth.what+" detail", rec, http.StatusOK)
		var one map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
			t.Fatal(err)
		}
		if string(one["caps"]) != "[]" {
			t.Fatalf("%s: detail caps %q: %s", auth.what, one["caps"], rec.Body.String())
		}
	}
}

// hdlHookEnv is a parent with no machines whose hub carries the given
// webhook notifier.
type hdlHookEnv struct {
	handler http.Handler
	parent  string
	sess    *admin.Session
	webLog  *bytes.Buffer
}

func hdlNewHookEnv(t *testing.T, n webhooks.Notifier) *hdlHookEnv {
	t.Helper()
	parent := t.TempDir()
	if _, _, err := admin.InitCreds(parent, admin.DefaultUsername, testPassword); err != nil {
		t.Fatal(err)
	}
	state := remote.NewHubState(parent)
	hub, err := remote.NewHub(remote.HubConfig{
		State:        state,
		Logger:       log.New(io.Discard, "", 0),
		PollTimeout:  300 * time.Millisecond,
		RelayTimeout: 5 * time.Second,
		OfflineAfter: 2 * time.Second,
		Notifier:     n,
	})
	if err != nil {
		t.Fatal(err)
	}
	sessMgr := admin.NewSessionManager()
	sess, err := sessMgr.Create()
	if err != nil {
		t.Fatal(err)
	}
	webLog := &bytes.Buffer{}
	h := NewHandler(hub, sessMgr, func() (*admin.AdminCreds, error) { return admin.LoadCreds(parent) }, parent, log.New(webLog, "", 0))
	return &hdlHookEnv{handler: h, parent: parent, sess: sess, webLog: webLog}
}

// hdlFakeResender is a dispatcher stand-in: it implements webhooks.Notifier
// and webhooks.Resender and records the ids it was asked to resend.
type hdlFakeResender struct {
	mu    sync.Mutex
	calls []string
}

func (f *hdlFakeResender) Emit(string, map[string]string) {}

func (f *hdlFakeResender) Resend(id string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.mu.Unlock()
	switch id {
	case "dl-aaaaaaaaaaaa":
		return "dl-bbbbbbbbbbbb", nil
	case "dl-full00000000":
		return "", fmt.Errorf("resend %s: %w", id, webhooks.ErrQueueFull)
	case "dl-broken000000":
		return "", errors.New(`append C:\hub\parent\deliveries.jsonl: the disk is full`)
	}
	return "", fmt.Errorf("%w: delivery %q", webhooks.ErrNotFound, id)
}

func (f *hdlFakeResender) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// hdlEmitOnly is a notifier that cannot resend.
type hdlEmitOnly struct{}

func (hdlEmitOnly) Emit(string, map[string]string) {}

// D14/DCONF-22: a resend goes through the running dispatcher: 202 with the
// NEW delivery id, 404 for an unknown delivery, 503 when the queue is full,
// a generic 500 otherwise, every attempt audited as its caller.
func TestHdlWebhookResendQueues(t *testing.T) {
	fake := &hdlFakeResender{}
	e := hdlNewHookEnv(t, fake)
	resend := func(id string, sess *admin.Session, token string) *httptest.ResponseRecorder {
		t.Helper()
		return hdlDo(t, e.handler, http.MethodPost, "/api/v1/webhooks/deliveries/"+id+"/resend", sess, token, nil)
	}

	rec := resend("dl-aaaaaaaaaaaa", e.sess, "")
	hdlWant(t, "resend", rec, http.StatusAccepted)
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body["deliveryId"] != "dl-bbbbbbbbbbbb" {
		t.Fatalf("resend answer %s", rec.Body.String())
	}
	last := hdlLastEntry(t, e.parent)
	if last.Op != "webhooks.delivery.resend" || last.Who != "admin" || last.Result != "ok" ||
		!strings.Contains(last.Target, "dl-aaaaaaaaaaaa") || !strings.Contains(last.Target, "dl-bbbbbbbbbbbb") {
		t.Fatalf("resend entry %+v", last)
	}

	rec = resend("dl-cccccccccccc", e.sess, "")
	hdlWant(t, "unknown delivery", rec, http.StatusNotFound)
	if last := hdlLastEntry(t, e.parent); last.Result != "error" || last.Target != "dl-cccccccccccc" {
		t.Fatalf("unknown resend entry %+v", last)
	}
	hdlWant(t, "queue full", resend("dl-full00000000", e.sess, ""), http.StatusServiceUnavailable)
	rec = resend("dl-broken000000", e.sess, "")
	hdlWant(t, "dispatcher failure", rec, http.StatusInternalServerError)
	if hdlErrorText(t, rec) != "internal error" {
		t.Fatalf("dispatcher failure answered %s", rec.Body.String())
	}
	if !strings.Contains(e.webLog.String(), "the disk is full") {
		t.Fatalf("dispatcher failure not logged: %q", e.webLog.String())
	}
	if strings.Contains(hdlAuditRaw(t, e.parent), `C:\\hub`) {
		t.Fatal("an internal path reached the audit log")
	}

	// A malformed id never reaches the dispatcher.
	before := len(fake.called())
	hdlWant(t, "malformed id", resend("bad%20id!", e.sess, ""), http.StatusNotFound)
	if got := fake.called(); len(got) != before {
		t.Fatalf("a malformed id reached the dispatcher: %v", got)
	}

	// A webhooks:admin token resends too, audited as the token.
	tok := hdlNewToken(t, e.parent, "hooks", "webhooks:admin")
	hdlWant(t, "token resend", resend("dl-aaaaaaaaaaaa", nil, tok), http.StatusAccepted)
	if last := hdlLastEntry(t, e.parent); last.Who != "token:hooks" || last.Result != "ok" {
		t.Fatalf("token resend entry %+v", last)
	}
}

// Without a dispatcher that can resend (none configured, or a notifier that
// only emits), a resend answers 503 instead of delivering synchronously.
func TestHdlWebhookResendNeedsDispatcher(t *testing.T) {
	for _, n := range []webhooks.Notifier{nil, hdlEmitOnly{}} {
		e := hdlNewHookEnv(t, n)
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/webhooks/deliveries/dl-aaaaaaaaaaaa/resend", e.sess, "", nil)
		hdlWant(t, fmt.Sprintf("resend with notifier %T", n), rec, http.StatusServiceUnavailable)
		if got := hdlErrorText(t, rec); got != "webhook delivery is not running" {
			t.Fatalf("notifier %T: %q", n, got)
		}
	}
}

// The deliveries list is newest first, carries error and resendOf, and
// never the payload; an unknown or malformed subscription id is 404.
func TestHdlWebhookDeliveriesNewestFirst(t *testing.T) {
	e := hdlNewHookEnv(t, nil)
	store := webhooks.NewStore(e.parent)
	sub, _, err := store.AddSubscription("ops", "https://hooks.example.test/in", []string{"profile.changed"})
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := store.AddSubscription("other", "https://hooks.example.test/other", []string{"profile.changed"})
	if err != nil {
		t.Fatal(err)
	}
	const payload = `{"event":"profile.changed","marker":"hdl-payload-marker"}`
	attempts := []webhooks.DeliveryAttempt{
		{ID: "dl-000000000001", Subscription: sub.ID, Event: "profile.changed", Attempt: 1, Status: "pending",
			HTTPStatus: 500, NextRetryAt: "2026-12-09T10:00:10Z", TS: "2026-12-09T10:00:00Z", Payload: payload, Error: "HTTP 500"},
		{ID: "dl-000000000001", Subscription: sub.ID, Event: "profile.changed", Attempt: 2, Status: "delivered",
			HTTPStatus: 200, TS: "2026-12-09T10:00:10Z", Payload: payload},
		{ID: "dl-000000000002", Subscription: other.ID, Event: "profile.changed", Attempt: 1, Status: "delivered",
			HTTPStatus: 200, TS: "2026-12-09T10:01:00Z", Payload: payload},
		{ID: "dl-000000000003", Subscription: sub.ID, Event: "profile.changed", Attempt: 1, Status: "failed",
			TS: "2026-12-09T10:05:00Z", Payload: payload, Error: "timeout", ResendOf: "dl-000000000001"},
	}
	var buf bytes.Buffer
	for _, a := range attempts {
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(e.parent, "deliveries.jsonl"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := hdlDo(t, e.handler, http.MethodGet, "/api/v1/webhooks/subscriptions/"+sub.ID+"/deliveries", e.sess, "", nil)
	hdlWant(t, "deliveries", rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), "hdl-payload-marker") || strings.Contains(rec.Body.String(), `"payload"`) {
		t.Fatalf("the payload was listed: %s", rec.Body.String())
	}
	var resp struct {
		Deliveries []map[string]any `json:"deliveries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Deliveries) != 3 {
		t.Fatalf("deliveries %s", rec.Body.String())
	}
	d0, d1, d2 := resp.Deliveries[0], resp.Deliveries[1], resp.Deliveries[2]
	if d0["id"] != "dl-000000000003" || d0["resendOf"] != "dl-000000000001" || d0["error"] != "timeout" {
		t.Fatalf("newest delivery %v", d0)
	}
	if d1["id"] != "dl-000000000001" || d1["attempt"] != float64(2) || d1["error"] != nil || d1["resendOf"] != nil {
		t.Fatalf("second delivery %v", d1)
	}
	if d2["attempt"] != float64(1) || d2["error"] != "HTTP 500" || d2["httpStatus"] != float64(500) || d2["nextRetryAt"] == nil {
		t.Fatalf("oldest delivery %v", d2)
	}
	for _, id := range []string{"wh-000000000000", "bad%20id!"} {
		hdlWant(t, "deliveries of "+id, hdlDo(t, e.handler, http.MethodGet, "/api/v1/webhooks/subscriptions/"+id+"/deliveries", e.sess, "", nil), http.StatusNotFound)
	}
}

// The AddSubscription error mapping uses errors.Is on the webhooks
// sentinels; anything else is a generic 500 whose detail stays in the log.
func TestHdlWebhookSubscriptionCreateErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		logged bool
	}{
		{fmt.Errorf("%w: %q", webhooks.ErrBadName, ""), http.StatusBadRequest, false},
		{webhooks.ErrBadURL, http.StatusBadRequest, false},
		{fmt.Errorf("parse url: %w", webhooks.ErrBadURL), http.StatusBadRequest, false},
		{webhooks.ErrNoEvents, http.StatusBadRequest, false},
		{fmt.Errorf("%w: %q", webhooks.ErrBadEvent, "x"), http.StatusBadRequest, false},
		{fmt.Errorf("%w: %q", webhooks.ErrDuplicateName, "ops"), http.StatusConflict, false},
		{fmt.Errorf("%w (max 20)", webhooks.ErrTooMany), http.StatusConflict, false},
		{errors.New(`write C:\hub\subscriptions.json: access denied`), http.StatusInternalServerError, true},
	}
	for _, c := range cases {
		status, msg, logged := hdlSubscriptionCreateError(c.err)
		if status != c.status || logged != c.logged {
			t.Fatalf("%v: got %d logged=%v, want %d logged=%v", c.err, status, logged, c.status, c.logged)
		}
		if c.logged && msg != "internal error" {
			t.Fatalf("storage fault answered %q", msg)
		}
		if !c.logged && msg != c.err.Error() {
			t.Fatalf("%v answered %q", c.err, msg)
		}
	}
}

// The 400 for an unknown event carries the store's whole error, which lists
// every valid event: the audit bound (256 bytes) cut it mid-list, so the
// answer uses the longer answer bound, and stays unaudited.
func TestHdlUnknownEventAnswerListsEveryEvent(t *testing.T) {
	e := hdlNewHookEnv(t, nil)
	for _, event := range []string{"", "x", "no.such.event", strings.Repeat("e", 300)} {
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/webhooks/subscriptions", e.sess, "",
			map[string]any{"name": "ops", "url": "https://hooks.example.test/in", "events": []string{event}})
		hdlWant(t, "unknown event of "+strconv.Itoa(len(event))+" bytes", rec, http.StatusBadRequest)
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(body.Error, "webhooks: unknown event: ") || !strings.HasSuffix(body.Error, ")") {
			t.Fatalf("event of %d bytes answered %q", len(event), body.Error)
		}
		for _, name := range webhooks.Events {
			if !strings.Contains(body.Error, name) {
				t.Fatalf("event of %d bytes: the answer lacks %q: %q", len(event), name, body.Error)
			}
		}
	}
	if raw := hdlAuditRaw(t, e.parent); raw != "" {
		t.Fatalf("refused input was audited: %s", raw)
	}
	// The bound still holds for an answer that echoes a huge request.
	long := hdlAnswerText(strings.Repeat("a", 4*hdlAnswerTextMax))
	if len(long) != hdlAnswerTextMax || !strings.HasSuffix(long, "...") {
		t.Fatalf("answer text of %d bytes, want %d ending in ...", len(long), hdlAnswerTextMax)
	}
	if got := hdlAnswerText("a\nb\x1b[31mc‮"); got != "a b [31mc " {
		t.Fatalf("answer text not cleaned: %q", got)
	}
}

// Subscription create and delete over REST: invalid input 400 (not
// audited), created 201 with the secret shown once and audited without it,
// unknown delete 404 (audited), malformed id 404 (not audited).
func TestHdlWebhookSubscriptionRest(t *testing.T) {
	e := hdlNewHookEnv(t, nil)
	create := func(what string, body map[string]any, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/webhooks/subscriptions", e.sess, "", body)
		hdlWant(t, what, rec, want)
		return rec
	}
	create("plain http to a remote host", map[string]any{"name": "ops", "url": "http://hooks.example.test/in", "events": []string{"profile.changed"}}, http.StatusBadRequest)
	create("no events", map[string]any{"name": "ops", "url": "https://hooks.example.test/in", "events": []string{}}, http.StatusBadRequest)
	create("unknown event", map[string]any{"name": "ops", "url": "https://hooks.example.test/in", "events": []string{"no.such.event"}}, http.StatusBadRequest)
	if raw := hdlAuditRaw(t, e.parent); raw != "" {
		t.Fatalf("refused input was audited: %s", raw)
	}

	rec := create("valid", map[string]any{"name": "ops", "url": "https://hooks.example.test/in", "events": []string{"profile.changed"}}, http.StatusCreated)
	var cr struct {
		Subscription webhookSubscriptionView `json:"subscription"`
		Secret       string                  `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		t.Fatal(err)
	}
	if cr.Secret == "" || cr.Subscription.ID == "" {
		t.Fatalf("create answer %s", rec.Body.String())
	}
	last := hdlLastEntry(t, e.parent)
	if last.Op != "webhooks.subscription.create" || last.Result != "ok" || last.Who != "admin" ||
		!strings.Contains(last.Target, "ops") || !strings.Contains(last.Target, cr.Subscription.ID) {
		t.Fatalf("create entry %+v", last)
	}
	list := hdlDo(t, e.handler, http.MethodGet, "/api/v1/webhooks/subscriptions", e.sess, "", nil)
	hdlWant(t, "list", list, http.StatusOK)
	for name, text := range map[string]string{"audit": hdlAuditRaw(t, e.parent), "web log": e.webLog.String(), "listing": list.Body.String()} {
		if strings.Contains(text, cr.Secret) {
			t.Fatalf("the signing secret reached the %s", name)
		}
	}

	hdlWant(t, "delete unknown", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/webhooks/subscriptions/wh-000000000000", e.sess, "", nil), http.StatusNotFound)
	if last := hdlLastEntry(t, e.parent); last.Op != "webhooks.subscription.delete" || last.Result != "error" {
		t.Fatalf("unknown delete entry %+v", last)
	}
	n := len(hdlAuditEntries(t, e.parent))
	hdlWant(t, "delete malformed", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/webhooks/subscriptions/bad%20id!", e.sess, "", nil), http.StatusNotFound)
	if got := len(hdlAuditEntries(t, e.parent)); got != n {
		t.Fatal("a malformed id was audited")
	}
	hdlWant(t, "delete", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/webhooks/subscriptions/"+cr.Subscription.ID, e.sess, "", nil), http.StatusOK)
	if last := hdlLastEntry(t, e.parent); last.Op != "webhooks.subscription.delete" || last.Result != "ok" || last.Target != cr.Subscription.ID {
		t.Fatalf("delete entry %+v", last)
	}
}

// C10-10: reveal answers 404 for a revoked or unknown machine and 400 for
// invalid input (before the TOTP re-check), with no internal text; a token
// never reveals.
func TestHdlRevealRevokedOrUnknownMachine(t *testing.T) {
	e := newHostsEnv(t)
	parent := e.state.Dir()
	inv, _, err := e.state.CreateInvite("gone", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.state.Enroll(inv, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SaveInventory("gone", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "dev", VarNames: []string{"API_URL"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.state.Revoke("gone"); err != nil {
		t.Fatal(err)
	}
	code := e.code(t)
	for _, c := range []struct {
		what, path string
		body       map[string]string
	}{
		{"invalid profile", "/api/v1/profiles/bad%20name!/reveal", map[string]string{"machine": "gone", "variable": "API_URL", "totpCode": code}},
		{"invalid variable", "/api/v1/profiles/dev/reveal", map[string]string{"machine": "gone", "variable": "1BAD", "totpCode": code}},
		{"variable with a space", "/api/v1/profiles/dev/reveal", map[string]string{"machine": "gone", "variable": "A B", "totpCode": code}},
		{"no code", "/api/v1/profiles/dev/reveal", map[string]string{"machine": "gone", "variable": "API_URL"}},
	} {
		rec := hdlDo(t, e.handler, http.MethodPost, c.path, e.sess, "", c.body)
		hdlWant(t, c.what, rec, http.StatusBadRequest)
		if strings.Contains(rec.Body.String(), "internal") {
			t.Fatalf("%s: %s", c.what, rec.Body.String())
		}
	}
	// The code was not spent by the refused requests.
	rec := hdlDo(t, e.handler, http.MethodPost, "/api/v1/profiles/dev/reveal", e.sess, "",
		map[string]string{"machine": "gone", "variable": "API_URL", "totpCode": code})
	hdlWant(t, "revoked machine", rec, http.StatusNotFound)
	if got := hdlErrorText(t, rec); got != "machine not found" {
		t.Fatalf("revoked machine answered %q", got)
	}
	last := hdlLastEntry(t, parent)
	if last.Op != "profiles.reveal" || last.Machine != "gone" || last.Result != "error" || last.Error != "machine not found" || last.Who != "admin" {
		t.Fatalf("reveal entry %+v", last)
	}
	e.freshSession(t)
	hdlWant(t, "unknown machine", hdlDo(t, e.handler, http.MethodPost, "/api/v1/profiles/dev/reveal", e.sess, "",
		map[string]string{"machine": "never", "variable": "API_URL", "totpCode": e.code(t)}), http.StatusNotFound)
	tok := hdlNewToken(t, parent, "reader", "read")
	hdlWant(t, "token reveal", hdlDo(t, e.handler, http.MethodPost, "/api/v1/profiles/dev/reveal", nil, tok,
		map[string]string{"machine": "kid", "variable": "API_URL", "totpCode": e.code(t)}), http.StatusForbidden)
}

// C10-14: relay errors are matched with errors.Is, so a wrapped sentinel
// keeps its status and audit text; anything else is a generic 500 whose
// detail goes to the hub log only.
func TestHdlRelayErrorMapping(t *testing.T) {
	var logBuf bytes.Buffer
	h := &apiHandlers{log: log.New(&logBuf, "", 0)}
	job := remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: "dev"}}
	cases := []struct {
		err    error
		status int
		audit  string
	}{
		{fmt.Errorf("relay: %w", fmt.Errorf("%w: %q", remote.ErrAgentNotFound, "x")), http.StatusNotFound, "machine not found"},
		{fmt.Errorf("relay: %w", remote.ErrAgentOffline), http.StatusConflict, "offline"},
		{fmt.Errorf("relay: %w", remote.ErrAgentReadOnly), http.StatusForbidden, "agent is read-only"},
		{fmt.Errorf("relay: %w", remote.ErrAgentNoHosts), http.StatusForbidden, "hosts editing was not granted"},
		{fmt.Errorf("relay: %w", remote.ErrRelayTimeout), http.StatusGatewayTimeout, "agent did not answer in time"},
		{fmt.Errorf("relay: %w", remote.ErrRelayNoAnswer), http.StatusGatewayTimeout, "no answer; the change may have been applied"},
		{errors.New(`open C:\hub\agents.json: access denied`), http.StatusInternalServerError, "relay failed"},
	}
	for _, c := range cases {
		out := h.hdlRelayErr("kid", job, c.err)
		if out.Status != c.status || out.Audit != c.audit || relayAuditMessage(c.err) != c.audit {
			t.Fatalf("%v: got %d %q, want %d %q", c.err, out.Status, out.Audit, c.status, c.audit)
		}
		if strings.Contains(out.Message, `C:\hub`) {
			t.Fatalf("internal text answered: %q", out.Message)
		}
	}
	if !strings.Contains(logBuf.String(), `C:\hub\agents.json`) {
		t.Fatalf("the relay failure detail was not logged: %q", logBuf.String())
	}
}

// C10-13: tag validation answers 400 with a safe text (not audited); a
// storage failure answers a generic 500 (audited), its detail never in the
// answer.
func TestHdlTagsErrorMapping(t *testing.T) {
	e := newPhaseCEnv(t, "offline:bare")
	rec := e.req(t, http.MethodPost, "/api/v1/tags", authFull, setTagsRequest{Machine: "bare", Tags: []string{"ok", "bad tag!"}})
	hdlWant(t, "invalid tag", rec, http.StatusBadRequest)
	if strings.Contains(hdlErrorText(t, rec), "bad tag!") {
		t.Fatalf("the invalid tag was echoed: %s", rec.Body.String())
	}
	tooMany := make([]string, hdlMaxMachineTags+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("t%d", i)
	}
	rec = e.req(t, http.MethodPost, "/api/v1/tags", authFull, setTagsRequest{Machine: "bare", Tags: tooMany})
	hdlWant(t, "too many tags", rec, http.StatusBadRequest)
	if raw := e.auditFile(t); raw != "" {
		t.Fatalf("refused tags were audited: %s", raw)
	}
	if err := os.WriteFile(filepath.Join(e.parent, "agents.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = e.req(t, http.MethodPost, "/api/v1/tags", authFull, setTagsRequest{Machine: "bare", Tags: []string{"fleet"}})
	hdlWant(t, "broken state", rec, http.StatusInternalServerError)
	if hdlErrorText(t, rec) != "internal error" || strings.Contains(rec.Body.String(), "agents.json") {
		t.Fatalf("storage failure answered %s", rec.Body.String())
	}
	if last := hdlLastEntry(t, e.parent); last.Op != "tags.set" || last.Result != "error" || last.Error != "internal error" {
		t.Fatalf("tags entry %+v", last)
	}
}

// D12: every hosts write, hosts apply/unapply and grant removal leaves one
// audit entry (none for a dry run) naming the group and hostnames, never the
// IP address.
func TestHdlHostsWritesAudited(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts)
	e.seedProfileHosts(t)
	parent := e.state.Dir()
	const ip = "10.9.8.7"
	add := func(dry bool) map[string]any {
		return map[string]any{"ip": ip, "hostnames": []string{"api.local"}, "group": "services", "dryRun": dry}
	}
	step := func(what, method, path string, body any, want int, op string) {
		t.Helper()
		hdlWant(t, what, hdlDo(t, e.handler, method, path, e.sess, "", body), want)
		if op == "" {
			return
		}
		last := hdlLastEntry(t, parent)
		if last.Op != op || last.Machine != "kid" || last.Who != "admin" {
			t.Fatalf("%s: entry %+v, want op %s", what, last, op)
		}
	}
	step("dry-run add", http.MethodPost, "/api/v1/machines/kid/hosts", add(true), http.StatusOK, "")
	if raw := hdlAuditRaw(t, parent); raw != "" {
		t.Fatalf("a dry run was audited: %s", raw)
	}
	step("add", http.MethodPost, "/api/v1/machines/kid/hosts", add(false), http.StatusOK, "hosts.add")
	if last := hdlLastEntry(t, parent); last.Group != "services" || last.Target != "api.local" || last.Result != "ok" {
		t.Fatalf("add entry %+v", last)
	}
	step("remove", http.MethodDelete, "/api/v1/machines/kid/hosts/api.local", map[string]any{"group": "services"}, http.StatusOK, "hosts.remove")
	if last := hdlLastEntry(t, parent); last.Target != "api.local" || last.Group != "services" {
		t.Fatalf("remove entry %+v", last)
	}
	step("re-add", http.MethodPost, "/api/v1/machines/kid/hosts", add(false), http.StatusOK, "hosts.add")
	step("disable group", http.MethodPost, "/api/v1/machines/kid/hosts/services/enabled", map[string]any{"enable": false}, http.StatusOK, "hosts.group.disable")
	step("enable group", http.MethodPost, "/api/v1/machines/kid/hosts/services/enabled", map[string]any{"enable": true}, http.StatusOK, "hosts.group.enable")
	step("apply profile", http.MethodPost, "/api/v1/machines/kid/profiles/dev/apply", map[string]any{"totpCode": e.code(t)}, http.StatusOK, "hosts.apply-profile")
	if last := hdlLastEntry(t, parent); last.Profile != "dev" {
		t.Fatalf("apply entry %+v", last)
	}
	e.freshSession(t)
	step("unapply", http.MethodPost, "/api/v1/machines/kid/hosts/apply", map[string]any{"totpCode": e.code(t)}, http.StatusOK, "hosts.unapply")
	e.freshSession(t)
	step("remove grant", http.MethodDelete, "/api/v1/machines/kid/grants/hosts", map[string]any{"totpCode": e.code(t)}, http.StatusOK, "grants.remove")
	if last := hdlLastEntry(t, parent); last.Target != "hosts" {
		t.Fatalf("grant entry %+v", last)
	}
	step("add without the grant", http.MethodPost, "/api/v1/machines/kid/hosts", add(false), http.StatusForbidden, "hosts.add")
	if last := hdlLastEntry(t, parent); last.Result != "error" || last.Error == "" {
		t.Fatalf("refused add entry %+v", last)
	}
	if strings.Contains(hdlAuditRaw(t, parent), ip) {
		t.Fatal("the IP address reached the audit log")
	}
}
