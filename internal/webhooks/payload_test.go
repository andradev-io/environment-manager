package webhooks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestBuildPayloadNamesOnly (D15): the outbound body carries event, ts and
// the allowed name fields, and nothing else.
func TestBuildPayloadNamesOnly(t *testing.T) {
	b, err := buildPayload("profile.changed", map[string]string{"machine": "laptop", "profile": "dev", "variable": "API_URL", "value": "VALUELEAK"}, time.Unix(1760000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, "VALUELEAK") {
		t.Fatal("unknown field leaked into payload")
	}
	if want := `{"event":"profile.changed","ts":"2025-10-09T08:53:20Z","machine":"laptop","profile":"dev","variable":"API_URL"}`; s != want {
		t.Errorf("payload:\n got %s\nwant %s", s, want)
	}
	// The fields each live event is emitted with (hub.go, api_login.go).
	for _, tc := range []struct {
		event  string
		fields map[string]string
		want   string
	}{
		{"machine.online", map[string]string{"machine": "laptop"},
			`{"event":"machine.online","ts":"2025-10-09T08:53:20Z","machine":"laptop"}`},
		{"operation.failed", map[string]string{"machine": "laptop", "op": "set", "profile": "dev", "error": `profile "dev" is read-only`},
			`{"event":"operation.failed","ts":"2025-10-09T08:53:20Z","machine":"laptop","op":"set","profile":"dev","error":"profile \"dev\" is read-only"}`},
		{"profile.changed", map[string]string{"machine": "laptop", "profile": "dev", "variable": "API_URL"},
			`{"event":"profile.changed","ts":"2025-10-09T08:53:20Z","machine":"laptop","profile":"dev","variable":"API_URL"}`},
		{"admin.login_failed", map[string]string{"user": "admin", "ip": "203.0.113.7"},
			`{"event":"admin.login_failed","ts":"2025-10-09T08:53:20Z","user":"admin","ip":"203.0.113.7"}`},
		{"machine.offline", nil, `{"event":"machine.offline","ts":"2025-10-09T08:53:20Z"}`},
	} {
		b, err := buildPayload(tc.event, tc.fields, time.Unix(1760000000, 0))
		if err != nil || string(b) != tc.want {
			t.Errorf("%s:\n got %s (%v)\nwant %s", tc.event, b, err, tc.want)
		}
	}
}

// TestPayloadKeysAreTheAllowedOnes (D15): whatever an emit point passes, the
// payload holds only event, ts, machine, profile, variable, op, error, user,
// ip, request and state (phase F).
func TestPayloadKeysAreTheAllowedOnes(t *testing.T) {
	fields := map[string]string{"value": "v", "secret": "s", "token": "t", "Machine": "x", "machine ": "y", "payload": "p", "spec": "git", "packageNames": "git", "plan": "p"}
	for _, k := range payloadFields {
		fields[k] = k + "-name"
	}
	fields["request"] = strings.Repeat("ab", 16) // request and state must be valid to be kept
	fields["state"] = "finished"
	b, err := buildPayload("operation.failed", fields, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("payload is not an object of strings: %v: %s", err, b)
	}
	allowed := map[string]bool{"event": true, "ts": true, "machine": true, "profile": true, "variable": true, "op": true, "error": true, "user": true, "ip": true, "request": true, "state": true}
	for k := range got {
		if !allowed[k] {
			t.Errorf("payload carries %q: %s", k, b)
		}
	}
	if len(got) != len(allowed) {
		t.Errorf("payload has %d keys, want %d: %s", len(got), len(allowed), b)
	}
}

// TestCleanField (D15): control characters become spaces, every string is
// cut to 256 bytes on a character boundary, invalid UTF-8 cannot pass.
func TestCleanField(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                 "plain",
		"two\nlines\r\n":        "two lines  ",
		"tab\there\x00\x1b[31m": "tab here  [31m",
		"del\x7fc1\u0085":       "del c1 ",
		"bad\xffutf8":           "bad\uFFFDutf8",
		"":                      "",
	} {
		if got := cleanField(in); got != want {
			t.Errorf("cleanField(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("a", 300)
	if got := cleanField(long); got != long[:maxFieldBytes] {
		t.Errorf("a 300-byte string is cut to %d bytes", len(got))
	}
	// A 3-byte character straddling byte 256 is dropped whole.
	multi := strings.Repeat("a", 254) + "€€"
	got := cleanField(multi)
	if len(got) > maxFieldBytes || !utf8.ValidString(got) || got != strings.Repeat("a", 254) {
		t.Errorf("cut inside a character: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	// The payload applies it to every field, the event name included.
	b, _ := buildPayload("operation.failed\n", map[string]string{"error": "a\nb" + strings.Repeat("x", 400), "machine": "m\x1b"}, time.Now())
	var p map[string]string
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p["event"] != "operation.failed " || p["machine"] != "m " || len(p["error"]) != maxFieldBytes || strings.ContainsAny(p["error"], "\n\r") {
		t.Errorf("cleaned payload: %q", p)
	}
}

// TestResendPayload: a stored payload is rebuilt through the payload
// builder; one the builder wrote comes back byte for byte, anything else is
// cut down to the allowed fields or refused.
func TestResendPayload(t *testing.T) {
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	orig, _ := buildPayload("operation.failed", map[string]string{"machine": "laptop", "op": "set", "profile": "dev", "error": `<"x"> & y`}, ts)
	got, err := resendPayload("operation.failed", string(orig))
	if err != nil || string(got) != string(orig) {
		t.Fatalf("rebuilt payload:\n got %s (%v)\nwant %s", got, err, orig)
	}
	tampered := `{"event":"machine.online","ts":"2026-12-01T10:00:00Z","machine":"laptop","value":"VALUELEAK","error":"` + strings.Repeat("e", 600) + `"}`
	got, err = resendPayload("machine.online", tampered)
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	var p map[string]string
	if err := json.Unmarshal(got, &p); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "VALUELEAK") || len(p["error"]) != maxFieldBytes || len(p) != 4 {
		t.Errorf("rebuilt payload kept what the builder never writes: %s", got)
	}
	for _, bad := range []string{"", "not json", `{"event":"machine.online"}`, `{"ts":"yesterday"}`, `{"ts":"2026-12-01T10:00:00Z","machine":7}`} {
		if _, err := resendPayload("machine.online", bad); err == nil {
			t.Errorf("payload %q accepted", bad)
		}
	}
}
