package parent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
)

// isHex reports whether s is n lowercase hexadecimal characters.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func TestWebhookAddListRemoveDeliveries(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())

	// Required flags are enforced by the CLI.
	if _, _, err := run(t, "parent", "webhook", "add", "--url", "https://example.com/hook", "--event", "machine.online"); err == nil || !strings.Contains(err.Error(), "--name") {
		t.Fatalf("missing --name: %v", err)
	}
	if _, _, err := run(t, "parent", "webhook", "add", "--name", "ops", "--event", "machine.online"); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("missing --url: %v", err)
	}
	if _, _, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook"); err == nil || !strings.Contains(err.Error(), "--event") {
		t.Fatalf("missing --event: %v", err)
	}
	if _, _, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "http://example.com/hook", "--event", "machine.online"); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("plain http to a non-loopback host accepted: %v", err)
	}
	if _, _, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "nope.event"); err == nil || !strings.Contains(err.Error(), "unknown event") {
		t.Fatalf("unknown event accepted: %v", err)
	}

	stdout, stderr, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "machine.online", "--event", "profile.changed")
	if err != nil {
		t.Fatalf("add: %v (%s)", err, stderr)
	}
	idx := strings.Index(stderr, "id wh-")
	if idx < 0 {
		t.Fatalf("add output missing subscription id: %q", stderr)
	}
	rest := stderr[idx+len("id "):]
	id := rest[:strings.IndexByte(rest, ')')]
	// Decision D19: the signing secret alone on stdout, one line; every
	// message on stderr, and the secret exactly once across both streams.
	secret := strings.TrimSuffix(stdout, "\n")
	if stdout != secret+"\n" || !isHex(secret, 64) {
		t.Fatalf("stdout is not the signing secret alone on one line: %q (stderr %q)", stdout, stderr)
	}
	if n := strings.Count(stdout+stderr, secret); n != 1 {
		t.Fatalf("signing secret shown %d times across stdout and stderr: %q %q", n, stdout, stderr)
	}
	if !strings.Contains(stderr, `subscription "ops" created`) || !strings.Contains(stderr, "shown only once") {
		t.Fatalf("add messages are not on stderr: %q", stderr)
	}

	stdout2, stderr2, err := run(t, "parent", "webhook", "add", "--name", "alt", "--url", "http://localhost:8080/hook", "--event", "machine.offline")
	if err != nil {
		t.Fatalf("add alt: %v (%s)", err, stderr2)
	}
	if secret2 := strings.TrimSuffix(stdout2, "\n"); !isHex(secret2, 64) || secret2 == secret {
		t.Fatalf("second subscription's secret: %q", stdout2)
	}
	idx = strings.Index(stderr2, "id wh-")
	if idx < 0 {
		t.Fatalf("add alt output missing id: %q", stderr2)
	}
	rest = stderr2[idx+len("id "):]
	id2 := rest[:strings.IndexByte(rest, ')')]

	list := mustRun(t, "parent", "webhook", "list")
	for _, want := range []string{id, id2, "ops", "https://example.com/hook", "machine.online", "machine.offline"} {
		if !strings.Contains(list, want) {
			t.Fatalf("webhook list %q missing %q", list, want)
		}
	}
	if strings.Contains(list, secret) {
		t.Fatalf("webhook list leaked the signing secret: %q", list)
	}
	js := mustRun(t, "parent", "webhook", "list", "--json")
	if strings.Contains(js, "secret") || strings.Contains(js, secret) {
		t.Fatalf("webhook list --json leaked the secret: %q", js)
	}

	// Deliveries of a fresh subscription are empty; unknown ids error.
	dl := mustRun(t, "parent", "webhook", "deliveries", id2)
	if strings.Contains(dl, "dl-") {
		t.Fatalf("unexpected deliveries: %q", dl)
	}
	if _, _, err := run(t, "parent", "webhook", "deliveries", "wh-nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("deliveries of unknown subscription: %v", err)
	}

	// Remove stops the subscription and drops its id from the listing.
	mustRun(t, "parent", "webhook", "remove", id)
	if list := mustRun(t, "parent", "webhook", "list"); strings.Contains(list, id) || !strings.Contains(list, id2) {
		t.Fatalf("webhook list after remove: %q", list)
	}
	if _, _, err := run(t, "parent", "webhook", "deliveries", id); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("deliveries after remove: %v", err)
	}
	if _, _, err := run(t, "parent", "webhook", "remove", id); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("remove unknown: %v", err)
	}
}

// wantNamesInOrder fails unless text names every one of names, in their
// order.
func wantNamesInOrder(t *testing.T, what, text string, names []string) {
	t.Helper()
	if len(names) == 0 {
		t.Fatalf("%s: no names to look for", what)
	}
	last := -1
	for _, n := range names {
		i := strings.Index(text, n)
		switch {
		case i < 0:
			t.Errorf("%s does not name %q: %q", what, n, text)
		case i < last:
			t.Errorf("%s names %q out of order: %q", what, n, text)
		default:
			last = i
		}
	}
}

// The --event help, the missing-event error and the unknown-event error name
// every event a subscription accepts, in the order of webhooks.Events, so
// nobody needs the docs to pick one.
func TestWebhookAddNamesValidEvents(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())

	help, _, err := run(t, "parent", "webhook", "add", "--help")
	if err != nil {
		t.Fatalf("webhook add --help: %v", err)
	}
	eventLine := ""
	for _, line := range strings.Split(help, "\n") {
		if strings.Contains(line, "--event") {
			eventLine = line
			break
		}
	}
	if eventLine == "" {
		t.Fatalf("webhook add --help has no --event line: %q", help)
	}
	wantNamesInOrder(t, "the --event help", eventLine, webhooks.Events)

	_, _, err = run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook")
	if err == nil {
		t.Fatal("a subscription without --event accepted")
	}
	if !strings.HasPrefix(err.Error(), "at least one --event is required (valid: ") || !strings.HasSuffix(err.Error(), ")") {
		t.Fatalf("the missing-event error does not end in the list of events: %v", err)
	}
	wantNamesInOrder(t, "the missing-event error", err.Error(), webhooks.Events)

	_, _, err = run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "nope.event")
	if err == nil {
		t.Fatal("unknown event accepted")
	}
	if !strings.Contains(err.Error(), `unknown event: "nope.event"`) {
		t.Fatalf("the error does not name the refused event: %v", err)
	}
	wantNamesInOrder(t, "the unknown-event error", err.Error(), webhooks.Events)
}

// The --event help and the missing-event error mark the events nothing emits
// yet, and adding a subscription with one says that it will receive nothing
// for it; a subscription to emitted events only gets no such note.
func TestWebhookAddMarksReservedEvents(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	reserved := webhooks.ReservedEvents()
	if len(reserved) == 0 {
		t.Skip("no reserved events left")
	}
	const marker = "; not emitted yet: "

	help, _, err := run(t, "parent", "webhook", "add", "--help")
	if err != nil {
		t.Fatalf("webhook add --help: %v", err)
	}
	_, _, err = run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook")
	if err == nil {
		t.Fatal("a subscription without --event accepted")
	}
	for what, text := range map[string]string{"the --event help": help, "the missing-event error": err.Error()} {
		before, after, ok := strings.Cut(text, marker)
		if !ok {
			t.Errorf("%s has no %q marker: %q", what, marker, text)
			continue
		}
		for _, e := range reserved {
			if strings.Contains(before, e) {
				t.Errorf("%s names the reserved event %q before the marker: %q", what, e, text)
			}
		}
		wantNamesInOrder(t, what+" after the marker", after, reserved)
		for _, e := range webhooks.EmittedEvents() {
			if strings.Contains(after, e) {
				t.Errorf("%s names the emitted event %q after the marker: %q", what, e, text)
			}
		}
	}

	_, stderr, err := run(t, "parent", "webhook", "add", "--name", "later", "--url", "https://example.com/hook",
		"--event", "machine.online", "--event", reserved[0])
	if err != nil {
		t.Fatalf("add with a reserved event: %v (%s)", err, stderr)
	}
	note := "note: " + reserved[0] + " is not emitted yet (reserved for a later phase); the subscription receives nothing for it until then\n"
	if !strings.Contains(stderr, note) {
		t.Fatalf("add with a reserved event: stderr %q lacks %q", stderr, note)
	}
	if strings.Contains(stderr, "machine.online is not emitted") {
		t.Fatalf("an emitted event is called not emitted: %q", stderr)
	}

	if len(reserved) > 1 {
		_, stderr, err = run(t, "parent", "webhook", "add", "--name", "later2", "--url", "https://example.com/hook",
			"--event", reserved[0], "--event", reserved[1])
		if err != nil {
			t.Fatalf("add with two reserved events: %v (%s)", err, stderr)
		}
		want := "note: " + reserved[0] + ", " + reserved[1] + " are not emitted yet (reserved for a later phase); the subscription receives nothing for them until then\n"
		if !strings.Contains(stderr, want) {
			t.Fatalf("add with two reserved events: stderr %q lacks %q", stderr, want)
		}
	}

	_, stderr, err = run(t, "parent", "webhook", "add", "--name", "now", "--url", "https://example.com/hook", "--event", "machine.offline")
	if err != nil {
		t.Fatalf("add with an emitted event: %v (%s)", err, stderr)
	}
	if strings.Contains(stderr, "not emitted yet") {
		t.Fatalf("a subscription to emitted events only got the reserved note: %q", stderr)
	}
}

// The delivery log keeps the payload so a delivery can be resent; the CLI
// shows the attempts and never that payload, as a table or as JSON.
func TestWebhookDeliveriesNeverShowPayload(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())

	_, stderr, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "machine.online")
	if err != nil {
		t.Fatalf("add: %v (%s)", err, stderr)
	}
	idx := strings.Index(stderr, "id wh-")
	if idx < 0 {
		t.Fatalf("add output missing subscription id: %q", stderr)
	}
	rest := stderr[idx+len("id "):]
	id := rest[:strings.IndexByte(rest, ')')]

	// Two attempts of one delivery, written the way the hub logs them, plus an
	// attempt of another subscription that must not be listed.
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	const marker = "PAYLOAD-MARKER"
	payload := `{"event":"machine.online","machine":"` + marker + `"}`
	var log []byte
	for _, d := range []webhooks.DeliveryAttempt{
		{ID: "dl-000000000001", Subscription: id, Event: "machine.online", Attempt: 1, Status: webhooks.StatusPending, HTTPStatus: 503, NextRetryAt: "2026-12-09T10:00:10Z", TS: "2026-12-09T10:00:00Z", Payload: payload},
		{ID: "dl-000000000001", Subscription: id, Event: "machine.online", Attempt: 2, Status: webhooks.StatusDelivered, HTTPStatus: 204, TS: "2026-12-09T10:00:10Z", Payload: payload},
		{ID: "dl-000000000002", Subscription: "wh-other", Event: "machine.offline", Attempt: 1, Status: webhooks.StatusFailed, TS: "2026-12-09T10:00:20Z", Payload: payload},
	} {
		line, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		log = append(append(log, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "deliveries.jsonl"), log, 0o600); err != nil {
		t.Fatal(err)
	}

	table := mustRun(t, "parent", "webhook", "deliveries", id)
	for _, want := range []string{"dl-000000000001", "machine.online", webhooks.StatusPending, webhooks.StatusDelivered, "503", "204", "2026-12-09T10:00:10Z"} {
		if !strings.Contains(table, want) {
			t.Errorf("deliveries table %q missing %q", table, want)
		}
	}
	js := mustRun(t, "parent", "webhook", "deliveries", id, "--json")
	var got []map[string]any
	if err := json.Unmarshal([]byte(js), &got); err != nil {
		t.Fatalf("deliveries --json is not a JSON list: %v (%q)", err, js)
	}
	if len(got) != 2 {
		t.Fatalf("deliveries --json has %d attempts, want 2: %q", len(got), js)
	}
	for name, out := range map[string]string{"table": table, "json": js} {
		if strings.Contains(out, marker) || strings.Contains(out, "payload") {
			t.Errorf("deliveries %s shows the payload: %q", name, out)
		}
		if strings.Contains(out, "dl-000000000002") {
			t.Errorf("deliveries %s lists another subscription's delivery: %q", name, out)
		}
	}
}
