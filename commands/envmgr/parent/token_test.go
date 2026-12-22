package parent

import (
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func TestTokenCreateListRevoke(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	seedTokenAdmin(t)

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
	} else if !strings.Contains(err.Error(), `"sudo"`) {
		t.Fatalf("unknown scope error does not name the scope: %v", err)
	}
	// Nothing above may have stored a token.
	if js := mustRun(t, "parent", "token", "list", "--json"); strings.TrimSpace(js) != "[]" {
		t.Fatalf("refused creates left tokens behind: %q", js)
	}

	stdout, stderr, err := run(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--scope", "profiles:write", "--expires", "90d")
	if err != nil {
		t.Fatalf("create: %v (%s)", err, stderr)
	}
	// Decision D19: the token alone on stdout, one line, so
	// TOKEN=$(envmgr parent token create ...) captures it; every message on
	// stderr, and the token exactly once across both streams.
	plain := strings.TrimSuffix(stdout, "\n")
	if stdout != plain+"\n" || !strings.HasPrefix(plain, admin.TokenPrefix) || len(plain) != len(admin.TokenPrefix)+64 || strings.ContainsAny(plain, " \t\r\n") {
		t.Fatalf("stdout is not the token alone on one line: %q (stderr %q)", stdout, stderr)
	}
	if n := strings.Count(stdout+stderr, plain); n != 1 {
		t.Fatalf("token shown %d times across stdout and stderr: %q %q", n, stdout, stderr)
	}
	if !strings.Contains(stderr, `token "ci" created`) || !strings.Contains(stderr, "shown only once") {
		t.Fatalf("create messages are not on stderr: %q", stderr)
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
	// The prefix column is the stored start of this token (what the panel
	// shows), not the constant every token begins with.
	if !strings.Contains(list, plain[:12]) || strings.Contains(list, plain[:13]) {
		t.Fatalf("token list %q does not show the 12-character prefix of the token", list)
	}
	if !strings.Contains(stderr, "prefix "+plain[:12]+",") {
		t.Fatalf("create output %q does not show the token's prefix", stderr)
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

// Every group under `parent` must be attached to it. The groups build their
// command by hand, and one that is only returned is silently unreachable:
// `envmgr parent admin init` then prints the parent help and exits 0.
func TestParentGroupCommandsReachable(t *testing.T) {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	for _, path := range [][]string{
		{"parent", "token", "create"},
		{"parent", "token", "list"},
		{"parent", "token", "revoke"},
		{"parent", "webhook", "add"},
		{"parent", "webhook", "list"},
		{"parent", "webhook", "remove"},
		{"parent", "webhook", "deliveries"},
		{"parent", "admin", "init"},
		{"parent", "service", "install"},
		{"parent", "service", "uninstall"},
		{"parent", "service", "status"},
	} {
		// Find only resolves the command; nothing runs.
		found, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		if want := "envmgr " + strings.Join(path, " "); found.CommandPath() != want {
			t.Errorf("%v resolves to %q, want %q", path, found.CommandPath(), want)
		}
	}
}

// A misspelled subcommand of a group is an error, never a help page with
// exit 0 that a script would take for success.
func TestGroupRejectsUnknownSubcommand(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, args := range [][]string{
		{"parent", "token", "revok", "ci"},
		{"parent", "webhook", "delete", "wh-0"},
		{"parent", "admin", "inti"},
		{"parent", "service", "instal"},
	} {
		if _, _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), "unknown command") || !strings.Contains(err.Error(), args[2]) {
			t.Errorf("%v: %v", args, err)
		}
	}
	// Without a subcommand a group shows its help and succeeds.
	for _, group := range []string{"token", "webhook", "admin", "service"} {
		if out := mustRun(t, "parent", group); !strings.Contains(out, "envmgr parent "+group) {
			t.Errorf("parent %s help: %q", group, out)
		}
	}
}

// seedTokenAdmin writes an admin into the hub folder of the current
// ENVMGR_HOME: a token is bound to the admin (phase G), so token create
// refuses without one. Call it after setting ENVMGR_HOME.
func seedTokenAdmin(t *testing.T) {
	t.Helper()
	dir, err := tokenParentDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.InitCreds(dir, admin.DefaultUsername, "token-test-password"); err != nil {
		t.Fatal(err)
	}
}
