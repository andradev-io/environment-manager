package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// C10 fix round, package ct: how a fan-out runs over its machines.

// c10ctResults decodes a fan-out answer.
func c10ctResults(t *testing.T, body []byte) []fanoutResult {
	t.Helper()
	var resp fanoutResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Results
}

// #33: when the hub cannot read its stored inventory, nothing is relayed
// and every machine reports the hub-side failure as code internal_error,
// not relay_error (nothing was relayed), with one "error" line per machine.
func TestC10FanoutInventoryReadFailureIsInternal(t *testing.T) {
	e := c10ctFanoutEnv(t)
	if err := os.WriteFile(filepath.Join(e.parent, "inventory.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := e.req(t, http.MethodPost, "/api/v1/fanout/use", authFull,
		map[string]any{"tags": []string{"fleet"}, "profile": "dev", "variable": "A", "value": "changed"})
	if rec.Code != http.StatusOK {
		t.Fatalf("fan-out: %s", c10ctAnswer(t, rec))
	}
	results := c10ctResults(t, rec.Body.Bytes())
	want := fanoutResult{Machine: "kid", Code: "internal_error", Error: "internal error"}
	if len(results) != 1 || results[0] != want {
		t.Fatalf("results %+v, want [%+v]", results, want)
	}
	entries := hdlAuditEntries(t, e.parent)
	if len(entries) != 1 || entries[0].Machine != "kid" || entries[0].Op != "fanout.set" ||
		entries[0].Result != "error" || entries[0].Error != "internal error" {
		t.Fatalf("audit lines %+v, want one fanout.set error for kid", entries)
	}
	if c10ctKidVars(t, e, "dev")["A"] != c10ctSeeded {
		t.Fatal("the fan-out reached kid although the inventory could not be read")
	}
}

// c10ctFanoutValue is the value the mid-run fan-out sets; it must reach the
// machine it was resolved for and no other.
const c10ctFanoutValue = "c10ct-fanout-prod-value"

// #30: a fan-out resolves its tags to enrolled machines once, then relays to
// them one after another. Just before each relay it checks that the machine
// is still the enrollment it resolved: a machine revoked meanwhile is
// skipped with reason not_found (it used to read "offline", as in "retry
// later"), and a name enrolled again meanwhile by another machine, which
// carries none of the tags (enrolling drops them, D18), is skipped with
// reason re-enrolled and gets nothing (it used to get the write, reported
// ok). Here machine a's job is held while b changes.
func TestC10FanoutSkipsMachinesChangedMidRun(t *testing.T) {
	cases := []struct {
		what   string
		change func(t *testing.T, e *coreEnv) *coreAgent // the new b, if any
		reason string
		audit  string
	}{
		{"revoked", func(t *testing.T, e *coreEnv) *coreAgent {
			if err := e.hub.State().Revoke("b"); err != nil {
				t.Fatal(err)
			}
			return nil
		}, "not_found", "machine not found"},
		{"enrolled again", func(t *testing.T, e *coreEnv) *coreAgent {
			if err := e.hub.State().Revoke("b"); err != nil {
				t.Fatal(err)
			}
			return coreStartAgent(t, e, "b", false)
		}, "re-enrolled", "machine enrolled again since its tags were read"},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			e := coreNewEnv(t)
			a := coreStartAgent(t, e, "a", true)
			oldB := coreStartAgent(t, e, "b", false)
			for _, m := range []string{"a", "b"} {
				if err := e.hub.State().SetTags(m, []string{"fleet"}); err != nil {
					t.Fatal(err)
				}
			}
			body := coreJSON(t, map[string]any{"tags": []string{"fleet"}, "profile": "p", "variable": "PROD_KEY", "value": c10ctFanoutValue})
			r := e.coreWithSession(coreRequest(http.MethodPost, "/api/v1/fanout/use", body, nil))
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- e.coreServe(r) }()
			select {
			case <-a.arrived:
			case <-time.After(10 * time.Second):
				t.Fatal("machine a never got its job")
			}
			newB := c.change(t, e)
			a.gate <- struct{}{}
			var rec *httptest.ResponseRecorder
			select {
			case rec = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the fan-out did not finish")
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("fan-out: %s", c10ctAnswer(t, rec))
			}
			want := []fanoutResult{{Machine: "a", OK: true}, {Machine: "b", Skipped: true, Reason: c.reason}}
			if got := c10ctResults(t, rec.Body.Bytes()); !slices.Equal(got, want) {
				t.Fatalf("results %+v, want %+v", got, want)
			}
			if p, err := a.store.Get("p"); err != nil || p.Vars["PROD_KEY"] != c10ctFanoutValue {
				t.Fatal("machine a did not get the write")
			}
			for _, s := range []*coreAgent{oldB, newB} {
				if s == nil {
					continue
				}
				if _, err := s.store.Get("p"); err == nil {
					t.Fatal("a machine b got the write")
				}
			}
			var bLine *auditEntry
			for _, en := range hdlAuditEntries(t, e.dir) {
				if en.Machine == "b" {
					bLine = &en
				}
			}
			if bLine == nil || bLine.Op != "fanout.set" || bLine.Result != "error" || bLine.Error != c.audit {
				t.Fatalf("b's audit line %+v, want fanout.set error %q", bLine, c.audit)
			}
		})
	}
}
