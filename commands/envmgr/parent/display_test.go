package parent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/hosts"
	agent "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// crafted are names an attacker could store through the HTTP API (or a
// child could answer): each tries to forge a row or a column, or to drive
// the terminal.
var crafted = []string{
	"x\x1b[1A\x1b[2Kgone",          // move up and erase the previous line
	"ci\nNAME2\tenvmgr_fake\tread", // a forged row with forged columns
	"title\x1b]0;owned\x07",        // OSC: retitle the window
	"bidi\u202egnp.exe",            // right-to-left override
	"c1\u009b2J",                   // C1 CSI, valid UTF-8
	"del\x7f",                      // DEL
	"bad\x9b2J",                    // a lone C1 byte: invalid UTF-8
	"zero\u200bwidth",              // invisible format character
	"tag\U000E0041\U000E0042",      // invisible tag characters
	`quote"x\n"`,                   // a raw name that mimics a quoted one
	"cr\rover",                     // carriage return: overwrite the line
}

// inert reports why out could still drive a terminal or forge lines: any
// control or invisible character other than the newlines and the spaces a
// table is made of, or invalid UTF-8.
func inert(out string) error {
	if !utf8.ValidString(out) {
		return errors.New("invalid UTF-8")
	}
	for _, r := range out {
		if r != '\n' && !strconv.IsPrint(r) {
			return errors.New("raw " + strconv.QuoteRune(r))
		}
	}
	return nil
}

func TestSafeText(t *testing.T) {
	for _, s := range []string{"ci", "ops-1.prod_x", "wh-0a1b2c3d4e5f", "machine.online,profile.changed", "https://example.com/hook?a=1", "café", "a b", ""} {
		if got := safeText(s); got != s {
			t.Errorf("safeText(%q) = %q, want it unchanged", s, got)
		}
	}
	for _, s := range crafted {
		got := safeText(s)
		if err := inert(got); err != nil {
			t.Errorf("safeText(%q) = %q: %v", s, got, err)
		}
		// Quoted, so it reads back to the very same name.
		if back, err := strconv.Unquote(got); err != nil || back != s {
			t.Errorf("safeText(%q) = %q does not unquote to the name (%q, %v)", s, got, back, err)
		}
	}
}

func TestSafeLine(t *testing.T) {
	for _, s := range []string{`profile "dev" not found`, "a\tb", "C:\\Users\\me\\hosts", ""} {
		if got := safeLine(s); got != s {
			t.Errorf("safeLine(%q) = %q, want it unchanged", s, got)
		}
	}
	// The notation is prompt.Printable's, as in the other commands.
	for in, want := range map[string]string{
		"evil\x1b]0;pwned\x07": `evil\x1b]0;pwned\x07`,
		"one\ntwo":             `one\x0atwo`,
		"back\rover":           `back\x0dover`,
		"bad\xffbyte":          `bad\xffbyte`,
		"bidi\u202e\tx":        "bidi\\u202e\tx",
		"c1\u009b":             `c1\x9b`,
	} {
		if got := safeLine(in); got != want {
			t.Errorf("safeLine(%q) = %q, want %q", in, got, want)
		}
	}
	for _, s := range crafted {
		if got := safeLine(s); inert(strings.ReplaceAll(got, "\t", " ")) != nil || strings.Contains(got, "\n") {
			t.Errorf("safeLine(%q) = %q is not one inert line", s, got)
		}
	}
	if got, want := safeLines("+a\n-b\x1b[1A\n"), "+a\n-b\\x1b[1A\n"; got != want {
		t.Errorf("safeLines kept or lost the wrong things: %q, want %q", got, want)
	}
}

// --json is for scripts, so it must decode to the exact stored names, and it
// is printed on terminals too, so it must hold no raw invisible character
// (encoding/json leaves DEL, C1 and format characters raw).
func TestWriteJSONIsExactAndInert(t *testing.T) {
	views := make([]subView, 0, len(crafted))
	for _, s := range crafted {
		views = append(views, subView{ID: "wh-1", Name: s, URL: "https://example.com/é", Events: []string{s}})
	}
	var b bytes.Buffer
	if err := writeJSON(&b, views); err != nil {
		t.Fatal(err)
	}
	if err := inert(b.String()); err != nil {
		t.Fatalf("--json output is not inert: %v\n%s", err, b.String())
	}
	if !strings.Contains(b.String(), "é") {
		t.Errorf("printable non-ASCII text was escaped: %s", b.String())
	}
	var back []subView
	if err := json.Unmarshal(b.Bytes(), &back); err != nil {
		t.Fatalf("--json output does not decode: %v\n%s", err, b.String())
	}
	for i, s := range crafted {
		// encoding/json turns invalid UTF-8 into U+FFFD when it encodes.
		if want := strings.ToValidUTF8(s, "\uFFFD"); back[i].Name != want || back[i].Events[0] != want {
			t.Errorf("name %q came back as %q", want, back[i].Name)
		}
	}
	// A stray invalid byte, which encoding/json never writes, comes out as an
	// escaped U+FFFD instead of passing through.
	esc := escapeJSONText([]byte("\"a\xffb\""))
	var s string
	if err := json.Unmarshal(esc, &s); err != nil || s != "a\uFFFDb" || inert(string(esc)) != nil || !utf8.Valid(esc) {
		t.Errorf("escapeJSONText of an invalid byte: %q (%q, %v)", esc, s, err)
	}
}

// tableRows returns the lines of a table with its header checked.
func tableRows(t *testing.T, out, header string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], header) {
		t.Fatalf("table without its header %q:\n%s", header, out)
	}
	return lines[1:]
}

// Every listing keeps one line per record, whatever the names hold, and
// shows a crafted name quoted next to an ordinary name shown as it is.
func TestTablesEscapeUntrustedText(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	var toks []tokenView
	var subs []subView
	var dels []deliveryView
	names := append([]string{"ci"}, crafted...)
	for _, s := range names {
		toks = append(toks, tokenView{Name: s, Prefix: "envmgr_0123a", Scopes: []string{"read"}, CreatedAt: now, ExpiresAt: now})
		subs = append(subs, subView{ID: "wh-1", Name: s, URL: "https://example.com/" + s, Events: []string{"machine.online"}, CreatedAt: now})
		dels = append(dels, deliveryView{ID: "dl-1", Event: "machine.online", Attempt: 1, Status: webhooks.StatusFailed, TS: "2026-12-09T10:00:00Z",
			Error: "x509: certificate is valid for " + s + ", not example.com", ResendOf: s})
	}
	for _, tc := range []struct {
		name, header string
		write        func(*bytes.Buffer) error
	}{
		{"token", "NAME", func(b *bytes.Buffer) error { return writeTokenTable(b, toks) }},
		{"subscription", "ID", func(b *bytes.Buffer) error { return writeSubscriptionTable(b, subs) }},
		{"delivery", "ID", func(b *bytes.Buffer) error { return writeDeliveryTable(b, dels) }},
	} {
		var b bytes.Buffer
		if err := tc.write(&b); err != nil {
			t.Fatal(err)
		}
		out := b.String()
		if err := inert(out); err != nil {
			t.Errorf("%s table is not inert: %v\n%s", tc.name, err, out)
		}
		rows := tableRows(t, out, tc.header)
		if len(rows) != len(names) {
			t.Errorf("%s table has %d rows for %d records:\n%s", tc.name, len(rows), len(names), out)
			continue
		}
		if !strings.Contains(rows[0], "ci") || strings.Contains(rows[0], strconv.Quote("ci")) {
			t.Errorf("%s table does not show the ordinary name as it is: %q", tc.name, rows[0])
		}
		for i, s := range crafted {
			if !strings.Contains(rows[i+1], strconv.Quote(s)) {
				t.Errorf("%s table row %q does not show %q quoted", tc.name, rows[i+1], s)
			}
		}
	}
}

// The listing commands themselves go through the safe writers: names stored
// before names were validated (or written by hand) cannot hide a row.
func TestListCommandsEscapeStoredNames(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	dir, err := agent.ParentDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	evil := "x\x1b[1A\x1b[2Kgone\nfake\trow"
	now := time.Now().UTC().Truncate(time.Second)
	toks, _ := json.Marshal([]admin.TokenRecord{
		{Name: "ci", Prefix: "envmgr_0123a", Hash: "not-a-hash", Scopes: []string{"read"}, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)},
		{Name: evil, Prefix: "envmgr_4567b", Hash: "not-a-hash", Scopes: []string{"read"}, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)},
	})
	subs, _ := json.Marshal([]webhooks.Subscription{
		{ID: "wh-000000000001", Name: "ops", URL: "https://example.com/hook", Events: []string{"machine.online"}, Secret: "s", CreatedAt: now},
		{ID: "wh-000000000002", Name: evil, URL: "https://example.com/hook", Events: []string{"machine.online"}, Secret: "s", CreatedAt: now},
	})
	for name, b := range map[string][]byte{"tokens.json": toks, "subscriptions.json": subs} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"parent", "token", "list"}, {"parent", "webhook", "list"}} {
		out := mustRun(t, args...)
		if err := inert(out); err != nil {
			t.Errorf("%v is not inert: %v\n%s", args, err, out)
		}
		if rows := tableRows(t, out, ""); len(rows) != 2 || !strings.Contains(out, strconv.Quote(evil)) {
			t.Errorf("%v does not show two rows with the crafted name quoted:\n%s", args, out)
		}
		js := mustRun(t, append(args, "--json")...)
		if err := inert(js); err != nil {
			t.Errorf("%v --json is not inert: %v\n%s", args, err, js)
		}
		var back []map[string]any
		if err := json.Unmarshal([]byte(js), &back); err != nil || len(back) != 2 || back[0]["name"] != evil && back[1]["name"] != evil {
			t.Errorf("%v --json does not give the exact name back (%v): %s", args, err, js)
		}
	}
}

// A child's group and host names go through safeText before the table.
func TestSafeGroupsEscapesChildNames(t *testing.T) {
	groups := []hosts.Group{{Name: "dev\x1b[2J", Enabled: true, Entries: []hosts.Entry{{IP: "10.0.0.1\n10.0.0.2", Hostnames: []string{"api.local", "x\u202ey"}}}}}
	var b bytes.Buffer
	if err := hosts.WriteTable(&b, safeGroups(groups)); err != nil {
		t.Fatal(err)
	}
	if err := inert(b.String()); err != nil {
		t.Fatalf("hosts table is not inert: %v\n%s", err, b.String())
	}
	if rows := tableRows(t, b.String(), "GROUP"); len(rows) != 1 || !strings.Contains(rows[0], "api.local") {
		t.Errorf("hosts table rows: %q", rows)
	}
	if groups[0].Name != "dev\x1b[2J" {
		t.Error("safeGroups changed the child's answer in place")
	}
}

// failWriter fails every write, like a closed stdout.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

// runFailingStdout runs args with a stdout that fails every write.
func runFailingStdout(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	var errOut bytes.Buffer
	root.SetOut(failWriter{})
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return errOut.String(), err
}

// holdsSecret reports whether text holds a run of 64 or more hexadecimal
// characters: the random part of an API token or a whole signing secret.
// The 12-character token prefix the messages show is far shorter.
func holdsSecret(text string) bool {
	run := 0
	for _, c := range text {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			if run++; run >= 64 {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

// The one-time secret only ever goes to stdout: when that write fails the
// command says so, and how to get rid of what it created, and never prints
// the secret anywhere else.
func TestCreateReportsAFailedSecretWrite(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	seedTokenAdmin(t)

	stderr, err := runFailingStdout(t, "parent", "token", "create", "--name", "ci", "--scope", "read", "--expires", "30d")
	if err == nil || !strings.Contains(err.Error(), "could not be written to stdout") || !strings.Contains(err.Error(), "envmgr parent token revoke ci") {
		t.Fatalf("token create with a failing stdout: %v", err)
	}
	if holdsSecret(err.Error() + stderr) {
		t.Fatalf("the token leaked outside stdout: %v %q", err, stderr)
	}
	// The token exists, as the message says; it is not silently revoked.
	if list := mustRun(t, "parent", "token", "list"); !strings.Contains(list, "ci") {
		t.Fatalf("token list after the failed write: %q", list)
	}

	stderr, err = runFailingStdout(t, "parent", "webhook", "add", "--name", "ops", "--url", "https://example.com/hook", "--event", "machine.online")
	if err == nil || !strings.Contains(err.Error(), "could not be written to stdout") || !strings.Contains(err.Error(), "envmgr parent webhook remove wh-") {
		t.Fatalf("webhook add with a failing stdout: %v", err)
	}
	if holdsSecret(err.Error() + stderr) {
		t.Fatalf("the signing secret leaked outside stdout: %v %q", err, stderr)
	}
	if list := mustRun(t, "parent", "webhook", "list"); !strings.Contains(list, "ops") {
		t.Fatalf("webhook list after the failed write: %q", list)
	}
}
