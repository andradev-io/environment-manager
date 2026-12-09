package parent

import (
	"strings"
	"testing"
)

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

	_, stderr, err := run(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "machine.online", "--event", "profile.changed")
	if err != nil {
		t.Fatalf("add: %v (%s)", err, stderr)
	}
	idx := strings.Index(stderr, "id wh-")
	if idx < 0 {
		t.Fatalf("add output missing subscription id: %q", stderr)
	}
	rest := stderr[idx+len("id "):]
	id := rest[:strings.IndexByte(rest, ')')]
	secret := ""
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if len(line) == 64 {
			secret = line
		}
	}
	if secret == "" {
		t.Fatalf("add output has no signing secret: %q", stderr)
	}
	if strings.Count(stderr, secret) != 1 {
		t.Fatalf("signing secret shown more than once: %q", stderr)
	}

	_, stderr2, err := run(t, "parent", "webhook", "add", "--name", "alt", "--url", "http://localhost:8080/hook", "--event", "machine.offline")
	if err != nil {
		t.Fatalf("add alt: %v (%s)", err, stderr2)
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
