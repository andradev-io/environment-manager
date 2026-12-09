package parent

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
)

func TestTokenCreateListRevoke(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())

	// Required flags are enforced by the CLI.
	if _, _, err := run(t, "parent", "token", "create", "--scope", "read", "--expires", "30d"); err == nil || !strings.Contains(err.Error(), "--name") {
		t.Fatalf("missing --name: %v", err)
	}
	if _, _, err := run(t, "parent", "token", "create", "--name", "x", "--expires", "30d"); err == nil || !strings.Contains(err.Error(), "--scope") {
		t.Fatalf("missing --scope: %v", err)
	}
	if _, _, err := run(t, "parent", "token", "create", "--name", "x", "--scope", "read"); err == nil || !strings.Contains(err.Error(), "--expires") {
		t.Fatalf("missing --expires: %v", err)
	}

	// Bad expiry and unknown scope are refused.
	if _, _, err := run(t, "parent", "token", "create", "--name", "x", "--scope", "read", "--expires", "forever"); err == nil {
		t.Fatal("bad expiry accepted")
	}
	if _, _, err := run(t, "parent", "token", "create", "--name", "x", "--scope", "sudo", "--expires", "30d"); err == nil {
		t.Fatal("unknown scope accepted")
	}

	_, stderr, err := run(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--scope", "profiles:write", "--expires", "90d")
	if err != nil {
		t.Fatalf("create: %v (%s)", err, stderr)
	}
	plain := ""
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, admin.TokenPrefix) && len(line) == len(admin.TokenPrefix)+64 {
			plain = line
		}
	}
	if plain == "" {
		t.Fatalf("create output has no plaintext token: %q", stderr)
	}
	if strings.Count(stderr, plain) != 1 {
		t.Fatalf("plaintext shown more than once: %q", stderr)
	}

	list := mustRun(t, "parent", "token", "list")
	for _, want := range []string{"ci", admin.TokenPrefix, "read", "profiles:write"} {
		if !strings.Contains(list, want) {
			t.Fatalf("token list %q missing %q", list, want)
		}
	}
	if strings.Contains(list, plain) {
		t.Fatalf("token list leaked the plaintext: %q", list)
	}
	js := mustRun(t, "parent", "token", "list", "--json")
	if strings.Contains(js, "hash") || strings.Contains(js, plain) {
		t.Fatalf("token list --json leaked secret material: %q", js)
	}

	// Duplicate active name errors.
	if _, _, err := run(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--expires", "30d"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate name: %v", err)
	}

	// Revoke drops the token from the listing; unknown names error.
	mustRun(t, "parent", "token", "revoke", "ci")
	if list := mustRun(t, "parent", "token", "list"); strings.Contains(list, "ci") {
		t.Fatalf("revoked token still listed: %q", list)
	}
	if _, _, err := run(t, "parent", "token", "revoke", "ci"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("revoke unknown: %v", err)
	}
}
