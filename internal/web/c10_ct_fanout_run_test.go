package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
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
