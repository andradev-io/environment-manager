package webhooks

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxFieldBytes caps every string of a payload (decision D15). A field is a
// name or a short message, never a document: a child's free-text error must
// not turn a webhook, and the delivery log that keeps the payload, into a
// channel for whatever the child chooses to send.
const maxFieldBytes = 256

// payloadFields are the only fields an event carries besides event and ts
// (D15): ids and names, never values. Emit keeps these and drops every other
// key at once, so an unknown field never even waits in the queue; the
// payload builder applies the same list again. request and state (phase F,
// the packages.* events) are checked as well: a request is a request id (32
// lower-case hex digits, made by the hub) and a state one of packageStates;
// any other value is dropped (validField).
var payloadFields = []string{"machine", "profile", "variable", "op", "error", "user", "ip", "request", "state"}

// packageStates is the closed list of package request states a packages.*
// payload may name: this package's copy of pkgrequest.States (decision 43:
// internal/webhooks imports nothing of envmgr), pinned to it by a test.
var packageStates = []string{
	"planning", "awaiting_approval", "running",
	"finished", "failed", "rejected", "expired", "cancelled", "plan_changed",
}

// validField reports whether v may be sent as the field k: a request must be
// a request id and a state one of packageStates; the other fields are names
// and texts that cleanField makes safe.
func validField(k, v string) bool {
	switch k {
	case "request":
		return isRequestID(v)
	case "state":
		for _, s := range packageStates {
			if v == s {
				return true
			}
		}
		return false
	}
	return true
}

// isRequestID reports whether s is 32 lower-case hex digits.
func isRequestID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// cleanField makes s safe to send and to log: invalid UTF-8 becomes U+FFFD,
// control characters become spaces (no forged lines in a receiver's log) and
// the result is cut to maxFieldBytes on a character boundary.
func cleanField(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) <= maxFieldBytes {
		return s
	}
	cut := maxFieldBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// allowedFields returns the payload fields of fields, cleaned. Any other key
// is dropped, and so is an empty value (the payload omits it anyway) and a
// request or state that is not valid (validField, checked before cleaning).
func allowedFields(fields map[string]string) map[string]string {
	out := make(map[string]string, len(payloadFields))
	for _, k := range payloadFields {
		if v := fields[k]; v != "" && validField(k, v) {
			out[k] = cleanField(v)
		}
	}
	return out
}

// payloadBody is the outbound JSON. Its field order is the wire order, which
// a resend reproduces byte for byte. request and state come last and are
// omitted when empty, so every payload without them is byte for byte what it
// was before phase F.
type payloadBody struct {
	Event    string `json:"event"`
	TS       string `json:"ts"`
	Machine  string `json:"machine,omitempty"`
	Op       string `json:"op,omitempty"`
	Profile  string `json:"profile,omitempty"`
	Variable string `json:"variable,omitempty"`
	Error    string `json:"error,omitempty"`
	User     string `json:"user,omitempty"`
	IP       string `json:"ip,omitempty"`
	Request  string `json:"request,omitempty"`
	State    string `json:"state,omitempty"`
}

// buildPayload renders the outbound body of one event: event, ts and the
// allowed fields only, every string cleaned and capped. operation.failed
// carries machine, op, profile and error; profile.changed carries variable
// for set and unset (D15); the packages.* events carry machine, request and
// state, and packages.failed error (phase F). Whatever else the emit point
// passed never leaves.
func buildPayload(event string, fields map[string]string, ts time.Time) ([]byte, error) {
	f := allowedFields(fields)
	return json.Marshal(payloadBody{
		Event:    cleanField(event),
		TS:       ts.UTC().Format(time.RFC3339),
		Machine:  f["machine"],
		Op:       f["op"],
		Profile:  f["profile"],
		Variable: f["variable"],
		Error:    f["error"],
		User:     f["user"],
		IP:       f["ip"],
		Request:  f["request"],
		State:    f["state"],
	})
}

// errBadPayload: a stored payload that is not one buildPayload could have
// written cannot be sent again.
var errBadPayload = errors.New("webhooks: the stored payload cannot be sent again")

// resendPayload rebuilds a logged payload through buildPayload, so a resend
// can only ever carry the allowed fields, however the log line got there.
// For a payload buildPayload wrote, the result is the same bytes: the event
// keeps the time it happened at; the signature carries the time of sending.
func resendPayload(event, stored string) ([]byte, error) {
	var m map[string]string
	if err := json.Unmarshal([]byte(stored), &m); err != nil {
		return nil, errBadPayload
	}
	ts, err := time.Parse(time.RFC3339, m["ts"])
	if err != nil {
		return nil, errBadPayload
	}
	return buildPayload(event, m, ts)
}
