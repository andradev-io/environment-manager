package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// D12: a write made with an API token is audited as token:<name>, the same
// write through the admin session as admin; neither line holds the value or
// the token.
func TestHdlAuditTokenWriteActor(t *testing.T) {
	e := newWriteEnv(t, remote.RoleReadWrite)
	parent := e.state.Dir()
	tok := hdlNewToken(t, parent, "deploy-bot", "profiles:write")

	hdlWant(t, "token set", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", nil, tok,
		setVarRequest{Variable: "API_URL", Value: writeTestValue}), http.StatusOK)
	last := hdlLastEntry(t, parent)
	if last.Who != "token:deploy-bot" || last.Op != "profiles.set" || last.Machine != "kid" ||
		last.Profile != "dev" || last.Variable != "API_URL" || last.Result != "ok" {
		t.Fatalf("token set entry %+v", last)
	}
	hdlWant(t, "token put", hdlDo(t, e.handler, http.MethodPut, "/api/v1/machines/kid/profiles/dev", nil, tok,
		putProfileRequest{Vars: map[string]string{"API_URL": writeTestValue}}), http.StatusOK)
	hdlWant(t, "token unset", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/profiles/dev/unset", nil, tok,
		unsetVarRequest{Variable: "API_URL"}), http.StatusOK)
	// A failed token write is attributed too.
	hdlWant(t, "token set on unknown machine", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/ghost/profiles/dev/set", nil, tok,
		setVarRequest{Variable: "API_URL", Value: writeTestValue}), http.StatusNotFound)
	hdlWant(t, "token delete", hdlDo(t, e.handler, http.MethodDelete, "/api/v1/machines/kid/profiles/dev", nil, tok, nil), http.StatusOK)
	for _, en := range hdlAuditEntries(t, parent) {
		if en.Who != "token:deploy-bot" {
			t.Fatalf("token write not attributed to the token: %+v", en)
		}
	}
	// The admin session's write is the admin's.
	hdlWant(t, "session set", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", e.sess, "",
		setVarRequest{Variable: "API_URL", Value: writeTestValue}), http.StatusOK)
	if last := hdlLastEntry(t, parent); last.Who != "admin" {
		t.Fatalf("session write attributed to %q", last.Who)
	}
	// Fan-out with a token: one line per machine, attributed to the token.
	hdlWant(t, "tags", hdlDo(t, e.handler, http.MethodPost, "/api/v1/tags", e.sess, "",
		setTagsRequest{Machine: "kid", Tags: []string{"fleet"}}), http.StatusOK)
	hdlWant(t, "token fanout", hdlDo(t, e.handler, http.MethodPost, "/api/v1/fanout/use", nil, tok,
		fanoutRequest{Tags: []string{"fleet"}, Profile: "dev", Variable: "REGION", Value: writeTestValue}), http.StatusOK)
	if last := hdlLastEntry(t, parent); last.Who != "token:deploy-bot" || last.Op != "fanout.set" || last.Machine != "kid" {
		t.Fatalf("token fan-out entry %+v", last)
	}
	raw := hdlAuditRaw(t, parent)
	if strings.Contains(raw, writeTestValue) || strings.Contains(raw, tok) {
		t.Fatalf("audit holds the value or the token: %s", raw)
	}
}

// D12: a value sent through any write path, on success or failure, never
// reaches the audit log or either log.
func TestHdlAuditNoInjectedValue(t *testing.T) {
	const injected = "hdl-injected-v4lue-9f3c"
	e := newWriteEnv(t, remote.RoleReadWrite)
	parent := e.state.Dir()
	tok := hdlNewToken(t, parent, "writer", "profiles:write")
	// An enrolled machine that never connects, and a reference profile the
	// inventory marks on kid.
	inv, _, err := e.state.CreateInvite("sleepy", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.state.Enroll(inv, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.state.SaveInventory("kid", remote.InventoryResult{
		Profiles: []remote.InventoryProfile{{Name: "refs", HasReferences: true}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"kid", "sleepy"} {
		hdlWant(t, "tags "+m, hdlDo(t, e.handler, http.MethodPost, "/api/v1/tags", e.sess, "",
			setTagsRequest{Machine: m, Tags: []string{"fleet"}}), http.StatusOK)
	}
	set := setVarRequest{Variable: "TOKEN", Value: injected}
	calls := []struct {
		what         string
		method, path string
		token        string
		body         any
		want         int
	}{
		{"set ok", http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", tok, set, http.StatusOK},
		{"set ok (session)", http.MethodPost, "/api/v1/machines/kid/profiles/dev/set", "", set, http.StatusOK},
		{"put ok", http.MethodPut, "/api/v1/machines/kid/profiles/dev", tok, putProfileRequest{Vars: map[string]string{"TOKEN": injected}}, http.StatusOK},
		{"set unknown machine", http.MethodPost, "/api/v1/machines/ghost/profiles/dev/set", tok, set, http.StatusNotFound},
		{"set offline machine", http.MethodPost, "/api/v1/machines/sleepy/profiles/dev/set", tok, set, http.StatusConflict},
		{"set reference profile", http.MethodPost, "/api/v1/machines/kid/profiles/refs/set", tok, set, http.StatusBadRequest},
		{"put reference profile", http.MethodPut, "/api/v1/machines/kid/profiles/refs", tok, putProfileRequest{Vars: map[string]string{"TOKEN": injected}}, http.StatusBadRequest},
		{"fanout use", http.MethodPost, "/api/v1/fanout/use", tok, fanoutRequest{Tags: []string{"fleet"}, Profile: "dev", Variable: "TOKEN", Value: injected}, http.StatusOK},
		{"template create", http.MethodPut, "/api/v1/templates/base?create=1", "", map[string]any{"vars": map[string]any{"TOKEN": injected}}, http.StatusOK},
		{"template push", http.MethodPost, "/api/v1/fanout/push-template", tok, fanoutRequest{Tags: []string{"fleet"}, Template: "base"}, http.StatusOK},
	}
	for _, c := range calls {
		sess := e.sess
		if c.token != "" {
			sess = nil
		}
		hdlWant(t, c.what, hdlDo(t, e.handler, c.method, c.path, sess, c.token, c.body), c.want)
	}
	raw := hdlAuditRaw(t, parent)
	if raw == "" {
		t.Fatal("nothing was audited")
	}
	for name, text := range map[string]string{"audit": raw, "web log": e.webLog.String(), "hub log": e.hubLog.String()} {
		if strings.Contains(text, injected) {
			t.Fatalf("the injected value reached the %s", name)
		}
	}
}

// D12: the {machine} path segment (and reveal's machine field) is checked
// with the hub's machine-name rule before any use: 400, nothing audited,
// nothing logged.
func TestHdlMachineNameValidated(t *testing.T) {
	e := newHostsEnv(t, remote.CapHosts, remote.CapInventory)
	parent := e.state.Dir()
	bad := []string{
		"bad name!",
		strings.Repeat("a", 65),
		"-lead",
		"x\nagent=laptop enrolled",
	}
	for _, m := range bad {
		seg := url.PathEscape(m)
		calls := []struct {
			method, path string
			body         any
		}{
			{http.MethodPut, "/api/v1/machines/" + seg + "/profiles/dev", putProfileRequest{Vars: map[string]string{}}},
			{http.MethodPost, "/api/v1/machines/" + seg + "/profiles/dev/set", setVarRequest{Variable: "A", Value: "1"}},
			{http.MethodPost, "/api/v1/machines/" + seg + "/profiles/dev/unset", unsetVarRequest{Variable: "A"}},
			{http.MethodDelete, "/api/v1/machines/" + seg + "/profiles/dev", nil},
			{http.MethodPost, "/api/v1/machines/" + seg + "/profiles/dev/apply", map[string]any{"dryRun": true}},
			{http.MethodPost, "/api/v1/machines/" + seg + "/hosts/apply", map[string]any{"dryRun": true}},
			{http.MethodPost, "/api/v1/machines/" + seg + "/hosts", map[string]any{"ip": "10.0.0.1", "hostnames": []string{"a.local"}}},
			{http.MethodDelete, "/api/v1/machines/" + seg + "/hosts/a.local", map[string]any{}},
			{http.MethodPost, "/api/v1/machines/" + seg + "/hosts/g1/enabled", map[string]any{"enable": true}},
			{http.MethodDelete, "/api/v1/machines/" + seg + "/grants/hosts", map[string]any{"totpCode": "123456"}},
			{http.MethodGet, "/api/v1/machines/" + seg, nil},
			{http.MethodGet, "/api/v1/machines/" + seg + "/inventory", nil},
			{http.MethodPost, "/api/v1/tags", setTagsRequest{Machine: m, Tags: []string{"x"}}},
			{http.MethodPost, "/api/v1/profiles/dev/reveal", map[string]string{"machine": m, "variable": "V", "totpCode": "123456"}},
		}
		for _, c := range calls {
			rec := hdlDo(t, e.handler, c.method, c.path, e.sess, "", c.body)
			hdlWant(t, fmt.Sprintf("%s %s", c.method, c.path), rec, http.StatusBadRequest)
			if got := hdlErrorText(t, rec); got != "invalid machine name" {
				t.Fatalf("%s %s: error %q", c.method, c.path, got)
			}
		}
	}
	if raw := hdlAuditRaw(t, parent); raw != "" {
		t.Fatalf("an invalid machine name reached the audit log: %s", raw)
	}
	for _, m := range bad {
		if strings.Contains(e.webLog.String(), m) {
			t.Fatalf("an invalid machine name reached the web log: %q", e.webLog.String())
		}
	}
	// The grant removal above never charged the TOTP limiter: the admin can
	// still act with a valid code from the same address.
	hdlWant(t, "grant removal after the refused ones", hdlDo(t, e.handler, http.MethodDelete,
		"/api/v1/machines/kid/grants/inventory", e.sess, "", map[string]string{"totpCode": e.code(t)}), http.StatusOK)
}

// D12: every audit field is bounded and stripped of control characters.
func TestHdlAuditTextBounds(t *testing.T) {
	if got := hdlAuditText("a\nb\x1b[31mc\u202ed\u2028e"); got != "a b [31mc d e" {
		t.Fatalf("control characters kept: %q", got)
	}
	long := strings.Repeat("é", 300) // 600 bytes
	got := hdlAuditText(long)
	if len(got) > hdlAuditTextMax || !strings.HasSuffix(got, "...") || !utf8.ValidString(got) {
		t.Fatalf("long text not cut on a rune boundary: %d bytes, %q", len(got), got[len(got)-8:])
	}
	if short := "names-only"; hdlAuditText(short) != short {
		t.Fatal("short text changed")
	}
	tags := make([]string, 40)
	for i := range tags {
		tags[i] = strings.Repeat("t", 300)
	}
	b := hdlBoundEntry(auditEntry{Tags: tags, Machine: strings.Repeat("m", 1000), Error: strings.Repeat("e\n", 1000)})
	if len(b.Tags) != hdlMaxEntryTags || len(b.Tags[0]) > hdlAuditTextMax || len(tags[0]) != 300 {
		t.Fatalf("tags not bounded (or the caller's slice changed): %d tags, %d bytes", len(b.Tags), len(b.Tags[0]))
	}
	if len(b.Machine) > hdlAuditTextMax || len(b.Error) > hdlAuditTextMax || strings.Contains(b.Error, "\n") {
		t.Fatalf("fields not bounded: machine %d, error %d", len(b.Machine), len(b.Error))
	}

	// End to end: a valid but huge variable name to an unknown machine.
	e := newWriteEnv(t, remote.RoleReadWrite)
	huge := strings.Repeat("A", 5000)
	hdlWant(t, "huge variable", hdlDo(t, e.handler, http.MethodPost, "/api/v1/machines/ghost/profiles/dev/set", e.sess, "",
		setVarRequest{Variable: huge, Value: "1"}), http.StatusNotFound)
	raw := hdlAuditRaw(t, e.state.Dir())
	if len(raw) > 2048 || strings.Contains(raw, huge) {
		t.Fatalf("audit line not bounded: %d bytes", len(raw))
	}
	if strings.Contains(e.webLog.String(), huge) {
		t.Fatal("web log holds the unbounded name")
	}
}

// C10-12: a failed rotation (rename or trim) never costs the entry; the
// failure is reported and the next append rotates.
func TestHdlAuditRotationFailureKeepsEntry(t *testing.T) {
	parent := t.TempDir()
	a := auditFor(parent)
	a.mu.Lock()
	a.maxBytes = 300
	a.renameHook = func(string, string) error { return errors.New("sharing violation") }
	a.mu.Unlock()
	failures := 0
	for i := 0; i < 8; i++ {
		if err := a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: fmt.Sprintf("p%02d", i), Result: "ok"}); err != nil {
			if !strings.Contains(err.Error(), "rotation failed") {
				t.Fatalf("append %d: %v", i, err)
			}
			failures++
		}
	}
	if failures == 0 {
		t.Fatal("the rename never failed: the test did not exercise a rotation")
	}
	if n := len(hdlAuditEntries(t, parent)); n != 8 {
		t.Fatalf("%d entries kept in the current file, want 8", n)
	}
	if rot, _ := filepath.Glob(filepath.Join(parent, "audit-*.jsonl")); len(rot) != 0 {
		t.Fatalf("rotated files despite the failing rename: %v", rot)
	}
	// Through the handler's recorder the failure is logged and the entry kept.
	var logBuf bytes.Buffer
	h := &apiHandlers{parentDir: parent, log: log.New(&logBuf, "", 0)}
	h.record(auditEntry{Op: "tags.set", Machine: "m", Result: "ok"})
	if !strings.Contains(logBuf.String(), "rotation failed") {
		t.Fatalf("rotation failure not logged: %q", logBuf.String())
	}
	if last := hdlLastEntry(t, parent); last.Op != "tags.set" {
		t.Fatalf("recorded entry lost: %+v", last)
	}
	// The rename works again: the next append rotates.
	a.mu.Lock()
	a.renameHook = nil
	a.mu.Unlock()
	if err := a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: "after", Result: "ok"}); err != nil {
		t.Fatalf("append after recovery: %v", err)
	}
	if entries := hdlAuditEntries(t, parent); len(entries) != 1 || entries[0].Profile != "after" {
		t.Fatalf("current file after the rotation: %+v", entries)
	}

	// A failing trim keeps the entry as well; the next rotation trims.
	a.mu.Lock()
	a.removeHook = func(string) error { return errors.New("access denied") }
	a.mu.Unlock()
	trimFailed := false
	for i := 0; i < 40; i++ {
		err := a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: fmt.Sprintf("t%02d", i), Result: "ok"})
		if err != nil {
			trimFailed = true
		}
		if last := hdlLastEntry(t, parent); last.Profile != fmt.Sprintf("t%02d", i) {
			t.Fatalf("entry t%02d lost after a failed trim", i)
		}
	}
	rot, _ := filepath.Glob(filepath.Join(parent, "audit-*.jsonl"))
	if !trimFailed || len(rot) <= maxAuditRotations {
		t.Fatalf("trim did not fail as set up: failed=%v rotations=%d", trimFailed, len(rot))
	}
	a.mu.Lock()
	a.removeHook = nil
	a.mu.Unlock()
	for i := 0; i < 6; i++ {
		_ = a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: fmt.Sprintf("u%02d", i), Result: "ok"})
	}
	if rot, _ := filepath.Glob(filepath.Join(parent, "audit-*.jsonl")); len(rot) > maxAuditRotations {
		t.Fatalf("%d rotations kept after the trim recovered", len(rot))
	}
}

// hdlPageAll follows the audit cursor from the newest entry to the end and
// returns the profiles (sequence labels) in the order served.
func hdlPageAll(t *testing.T, e *phaseCEnv, limit int) []string {
	t.Helper()
	var got []string
	before := ""
	for page := 0; page < 1000; page++ {
		path := fmt.Sprintf("/api/v1/audit?limit=%d", limit)
		if before != "" {
			path += "&before=" + url.QueryEscape(before)
		}
		rec := e.req(t, http.MethodGet, path, authFull, nil)
		hdlWant(t, "audit page", rec, http.StatusOK)
		var resp auditResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Entries) > limit {
			t.Fatalf("page of %d entries, limit %d", len(resp.Entries), limit)
		}
		for _, en := range resp.Entries {
			got = append(got, en.Profile)
		}
		if resp.Next == "" {
			return got
		}
		if len(resp.Entries) == 0 {
			t.Fatal("empty page with a next cursor")
		}
		before = resp.Next
	}
	t.Fatal("paging never ended")
	return nil
}

// hdlAppendSeq appends n entries labelled p<from>..p<from+n-1>.
func hdlAppendSeq(t *testing.T, a *auditLogger, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		if err := a.Append(auditEntry{Op: "profiles.set", Machine: "m", Profile: fmt.Sprintf("p%03d", i), Result: "ok"}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
}

// C10-08: GET /api/v1/audit pages newest first through the current and the
// rotated files with a working before cursor, next is omitted at the end,
// and a cursor stays valid when the current file is rotated between pages.
func TestHdlAuditPagingAcrossRotations(t *testing.T) {
	e := newPhaseCEnv(t)
	a := auditFor(e.parent)
	a.mu.Lock()
	a.maxBytes = 600
	a.mu.Unlock()
	hdlAppendSeq(t, a, 0, 30)

	// The retained entries, newest first, straight from the files.
	files := hdlAuditFiles(t, e.parent)
	if len(files) < 3 {
		t.Fatalf("expected several audit files, got %v", files)
	}
	var want []string
	for i := 29; i >= 0; i-- {
		label := fmt.Sprintf("p%03d", i)
		if strings.Contains(hdlAuditRaw(t, e.parent), `"profile":"`+label+`"`) {
			want = append(want, label)
		}
	}
	current := hdlAuditEntries(t, e.parent)
	if len(want) <= len(current) {
		t.Fatalf("rotated files hold nothing: %d retained, %d current", len(want), len(current))
	}
	for _, limit := range []int{1, 4, 7, 1000} {
		got := hdlPageAll(t, e, limit)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("limit %d: paged %v, want %v", limit, got, want)
		}
	}

	// A cursor taken before a rotation still continues right after the
	// last entry it returned.
	rec := e.req(t, http.MethodGet, "/api/v1/audit?limit=2", authFull, nil)
	var first auditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Entries) != 2 || first.Entries[1].Profile != "p028" || first.Next == "" {
		t.Fatalf("first page %+v", first)
	}
	hdlAppendSeq(t, a, 30, 8) // rotates the current file at least once
	rec = e.req(t, http.MethodGet, "/api/v1/audit?limit=3&before="+url.QueryEscape(first.Next), authFull, nil)
	hdlWant(t, "page after rotation", rec, http.StatusOK)
	var second auditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Entries) != 3 || second.Entries[0].Profile != "p027" || second.Entries[2].Profile != "p025" {
		t.Fatalf("page after rotation %+v", second.Entries)
	}

	// Malformed and unknown cursors are refused.
	for _, c := range []string{"zzz", "0123456789abcdef", "0123456789abcdef.3", "0123456789ABCDEF.3", "0123456789abcdef.-1"} {
		rec := e.req(t, http.MethodGet, "/api/v1/audit?before="+url.QueryEscape(c), authFull, nil)
		hdlWant(t, "cursor "+c, rec, http.StatusBadRequest)
	}
	// A cursor into a file that was trimmed away is refused as expired.
	all := hdlPageAll(t, e, 1000)
	oldest := all[len(all)-1]
	var stale string
	before := ""
	for {
		path := "/api/v1/audit?limit=1"
		if before != "" {
			path += "&before=" + url.QueryEscape(before)
		}
		rec := e.req(t, http.MethodGet, path, authFull, nil)
		var resp auditResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Entries) == 1 && resp.Entries[0].Profile == oldest {
			break
		}
		stale, before = resp.Next, resp.Next
		if before == "" {
			t.Fatal("never reached the oldest entry")
		}
	}
	hdlAppendSeq(t, a, 38, 40) // trims every file that existed
	rec = e.req(t, http.MethodGet, "/api/v1/audit?before="+url.QueryEscape(stale), authFull, nil)
	hdlWant(t, "expired cursor", rec, http.StatusBadRequest)
	// Limits are still checked.
	for _, l := range []string{"0", "1001", "x"} {
		hdlWant(t, "limit "+l, e.req(t, http.MethodGet, "/api/v1/audit?limit="+l, authFull, nil), http.StatusBadRequest)
	}
}

// The rotation stamp is strictly newer than every rotation on disk, and the
// legacy "-<i>" collision names sort after their plain twin.
func TestHdlAuditRotationOrder(t *testing.T) {
	parent := t.TempDir()
	future := time.Now().Add(time.Hour).UnixNano()
	for _, name := range []string{
		fmt.Sprintf("audit-%d.jsonl", future),
		fmt.Sprintf("audit-%d-1.jsonl", future),
		"audit-notastamp.jsonl",
	} {
		if err := os.WriteFile(filepath.Join(parent, name), []byte(`{"op":"old"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := auditFor(parent)
	a.mu.Lock()
	a.maxBytes = 1
	a.mu.Unlock()
	if err := a.Append(auditEntry{Op: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Append(auditEntry{Op: "second"}); err != nil { // rotates "first"
		t.Fatal(err)
	}
	a.mu.Lock()
	rotated, err := a.hdlRotatedLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(rotated) != 3 {
		t.Fatalf("rotated files %+v", rotated)
	}
	if rotated[0].nano != future || rotated[0].seq != 0 || rotated[1].seq != 1 || rotated[2].nano <= future {
		t.Fatalf("rotation order %+v", rotated)
	}
	if _, err := os.Stat(filepath.Join(parent, "audit-notastamp.jsonl")); err != nil {
		t.Fatalf("a file the logger does not own was touched: %v", err)
	}
}
