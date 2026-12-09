package web

import (
	"io"
	"log"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// TestC10clFanoutRelayNotFoundKeepsItsCode (C10 #30, ct checker): a machine
// revoked in the instant after fanoutOne's identity check and before its
// relay makes Hub.Relay answer ErrAgentNotFound. The fan-out reports that
// with its own code as the skip reason (not_found, audited "machine not
// found"), never as "offline", which reads as "retry later". The revoke runs
// inside jobFor, which fanoutOne calls between the check and the relay.
func TestC10clFanoutRelayNotFoundKeepsItsCode(t *testing.T) {
	e := newC10csEnv(t)
	h := &apiHandlers{hub: e.hub, log: log.New(io.Discard, "", 0)}
	rec, err := e.state.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	revoked := false
	jobFor := func(machine string) remote.Job {
		if err := e.state.Revoke(machine); err != nil {
			t.Fatal(err)
		}
		revoked = true
		return remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: "dev", Var: "A_VAR", Value: c10clPtr("v")}}
	}
	res, audit := h.fanoutOne(rec, "dev", map[string]remote.InventoryResult{}, nil, jobFor)
	if !revoked {
		t.Fatal("fanoutOne never built the job: the identity check refused kid")
	}
	want := fanoutResult{Machine: "kid", Skipped: true, Reason: "not_found"}
	if res != want || audit != "machine not found" {
		t.Fatalf("result %+v audited %q, want %+v audited %q", res, audit, want, "machine not found")
	}
	if _, err := e.store.Get("dev"); err == nil {
		t.Fatal("the revoked machine got the write")
	}
}

func c10clPtr(s string) *string { return &s }
