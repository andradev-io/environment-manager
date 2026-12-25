package webhooks

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Phase F contracts: the packages.* payloads carry machine, request and state
// (plus error on packages.failed). request must be a request id and state a
// child state; anything else is dropped before it can leave, and every
// payload without the two keys is byte for byte what it was before phase F.

const testRequestID = "0123456789abcdef0123456789abcdef"

func TestPackagesPayloadKeys(t *testing.T) {
	ts := time.Unix(1760000000, 0)
	for _, tc := range []struct {
		event  string
		fields map[string]string
		want   string
	}{
		{"packages.requested", map[string]string{"machine": "laptop", "request": testRequestID, "state": "awaiting_approval"},
			`{"event":"packages.requested","ts":"2025-10-09T08:53:20Z","machine":"laptop","request":"` + testRequestID + `","state":"awaiting_approval"}`},
		{"packages.finished", map[string]string{"machine": "laptop", "request": testRequestID, "state": "finished"},
			`{"event":"packages.finished","ts":"2025-10-09T08:53:20Z","machine":"laptop","request":"` + testRequestID + `","state":"finished"}`},
		{"packages.failed", map[string]string{"machine": "laptop", "request": testRequestID, "state": "failed", "error": "an install failed on the machine"},
			`{"event":"packages.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop","error":"an install failed on the machine","request":"` + testRequestID + `","state":"failed"}`},
	} {
		b, err := buildPayload(tc.event, tc.fields, ts)
		if err != nil || string(b) != tc.want {
			t.Errorf("%s:\n got %s (%v)\nwant %s", tc.event, b, err, tc.want)
		}
		// a resend rebuilds the same bytes, request and state included
		again, err := resendPayload(tc.event, string(b))
		if err != nil || string(again) != tc.want {
			t.Errorf("%s resend:\n got %s (%v)\nwant %s", tc.event, again, err, tc.want)
		}
	}
}

// A request that is not 32 lower-case hex digits and a state outside the
// child states are dropped, in the payload builder, on the emit path
// (allowedFields) and on a resend; the other fields stay.
func TestPackagesPayloadDropsInvalidValues(t *testing.T) {
	badRequests := []string{
		"0123456789ABCDEF0123456789ABCDEF",    // upper case
		testRequestID[:31],                    // short
		testRequestID + "0",                   // long
		"0123456789abcdeg0123456789abcdef",    // not hex
		" 123456789abcdef0123456789abcdef",    // a space
		"0123456789abcdef\n123456789abcdef",   // a newline
		"0123456789abcdef0123456789abcde\x00", // a control character
		"git",                                 // a package name
		strings.Repeat("a", 64),               // a plan id
	}
	badStates := []string{"held", "requested", "FINISHED", "finished ", "finished\n", "done", "awaiting-approval", "needs_person", "install_failed"}
	for _, r := range badRequests {
		for _, s := range append(badStates, "finished") {
			fields := map[string]string{"machine": "laptop", "request": r, "state": s}
			got := allowedFields(fields)
			if _, ok := got["request"]; ok {
				t.Errorf("request %q kept on the emit path", r)
			}
			wantState := s == "finished"
			if _, ok := got["state"]; ok != wantState {
				t.Errorf("state %q kept=%v on the emit path", s, ok)
			}
			if got["machine"] != "laptop" {
				t.Errorf("machine dropped with request %q state %q", r, s)
			}
			b, err := buildPayload("packages.finished", fields, time.Unix(1760000000, 0))
			if err != nil {
				t.Fatal(err)
			}
			want := `{"event":"packages.finished","ts":"2025-10-09T08:53:20Z","machine":"laptop"}`
			if wantState {
				want = `{"event":"packages.finished","ts":"2025-10-09T08:53:20Z","machine":"laptop","state":"finished"}`
			}
			if string(b) != want {
				t.Errorf("request %q state %q:\n got %s\nwant %s", r, s, b, want)
			}
		}
	}
	// a stored payload with a tampered request or state loses it on a resend
	tampered := `{"event":"packages.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop","request":"../../etc/passwd","state":"held"}`
	got, err := resendPayload("packages.failed", tampered)
	if err != nil || string(got) != `{"event":"packages.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop"}` {
		t.Errorf("tampered resend: %s (%v)", got, err)
	}
}

// Every payload without request and state stays byte for byte what phase D
// and E wrote: the two keys come last and are omitted when empty.
func TestPayloadsWithoutPackagesKeysUnchanged(t *testing.T) {
	ts := time.Unix(1760000000, 0)
	for _, tc := range []struct {
		event  string
		fields map[string]string
		want   string
	}{
		{"operation.failed", map[string]string{"machine": "laptop", "op": "set", "profile": "dev", "variable": "API_URL", "error": "boom", "user": "admin", "ip": "203.0.113.7"},
			`{"event":"operation.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop","op":"set","profile":"dev","variable":"API_URL","error":"boom","user":"admin","ip":"203.0.113.7"}`},
		{"dotfiles.changed", map[string]string{"machine": "laptop", "op": "dotfiles.pull"},
			`{"event":"dotfiles.changed","ts":"2025-10-09T08:53:20Z","machine":"laptop","op":"dotfiles.pull"}`},
		{"hosts.changed", map[string]string{"machine": "laptop", "profile": "dev"},
			`{"event":"hosts.changed","ts":"2025-10-09T08:53:20Z","machine":"laptop","profile":"dev"}`},
		{"machine.inventory_changed", map[string]string{"machine": "laptop", "request": "", "state": ""},
			`{"event":"machine.inventory_changed","ts":"2025-10-09T08:53:20Z","machine":"laptop"}`},
	} {
		b, err := buildPayload(tc.event, tc.fields, ts)
		if err != nil || string(b) != tc.want {
			t.Errorf("%s:\n got %s (%v)\nwant %s", tc.event, b, err, tc.want)
		}
	}
	// a delivery logged before phase F resends unchanged
	old := `{"event":"profile.changed","ts":"2026-12-01T10:00:00Z","machine":"laptop","profile":"dev","variable":"API_URL"}`
	if got, err := resendPayload("profile.changed", old); err != nil || string(got) != old {
		t.Errorf("old payload resend: %s (%v)", got, err)
	}
}

// The webhooks package keeps its own copy of the child states (it imports
// nothing of envmgr); it must equal pkgrequest.States, in order, and never
// hold a hub-only state.
func TestPackageStatesCopyMatchesPkgrequest(t *testing.T) {
	if !slices.Equal(packageStates, pkgrequest.States) {
		t.Fatalf("webhooks copy %v differs from pkgrequest.States %v", packageStates, pkgrequest.States)
	}
	for _, s := range pkgrequest.HubOnlyStates {
		if validField("state", s) {
			t.Fatalf("hub-only state %q is a payload state", s)
		}
	}
	for _, s := range pkgrequest.States {
		if !validField("state", s) {
			t.Fatalf("state %q refused", s)
		}
	}
	if !isRequestID(testRequestID) || !pkgrequest.ValidRequestID(testRequestID) {
		t.Fatal("test request id")
	}
}
