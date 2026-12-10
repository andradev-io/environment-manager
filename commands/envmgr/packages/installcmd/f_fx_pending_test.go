package installcmd

// `envmgr packages pending approve` (admin panel phase F, section 5; section
// 12 groups 1 and 11), fix round FX-C: approvable's own expiry and binding
// checks, each pinned on its own, and --pause on a command line cobra would
// have refused (a missing or extra argument, an unknown flag), so the
// console the tray opens shows the error and waits. Fakes only.

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// approvable checks the expiry and the binding itself, not only through the
// store's sweep: Store.Update reads the binding id before it takes its lock,
// so a `join --force` (or the clock) can move between that read and the
// check. A record the sweep let through is refused when it is expired at the
// check's now, or of another binding than parent.json holds then.
func TestApprovableChecksExpiryAndBindingItself(t *testing.T) {
	p := newPendingWorld(t)
	pl := p.plan(namesSpec("jq"))
	rec := p.record(namesSpec("jq"), &pl)
	now := p.clock()

	// The control: waiting, in time, this binding, allowed, acknowledged.
	if label, err := approvable(p.dir, rec, now); err != nil || label != `"hub"` {
		t.Fatalf("control: %q %v", label, err)
	}

	refused := func(what string, err error, want string) {
		t.Helper()
		if err == nil || exitcode.Code(err) != exitcode.Refused || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "nothing was run") {
			t.Fatalf("%s: %v (code %d), want a refusal with %q", what, err, exitcode.Code(err), want)
		}
	}

	// Expiry: at expiresAt and after it.
	for _, at := range []time.Time{rec.ExpiresAt, rec.ExpiresAt.Add(time.Second)} {
		_, err := approvable(p.dir, rec, at)
		refused("expired at "+at.String(), err, "this request has expired")
	}
	if _, err := approvable(p.dir, rec, rec.ExpiresAt.Add(-time.Second)); err != nil {
		t.Fatalf("a second before expiresAt: %v", err)
	}

	// Another binding: the record's binding id is not the one of parent.json.
	other := rec
	other.BindingID = pkgrequest.BindingIDOf(newCredential(t))
	_, err := approvable(p.dir, other, now)
	refused("another binding", err, "the request came through another parent binding")

	// The same, the other way round: `join --force` after the record was
	// read (same parent label, a new credential, packages allowed).
	p.bind("hub", true)
	_, err = approvable(p.dir, rec, now)
	refused("join --force", err, "the request came through another parent binding")
}

// --pause holds the console open on a command line that does not parse too:
// the error is printed, then the pause, and main prints nothing again (the
// exit code stays). A flag error goes through the packages command's flag
// error func (here the test root's, which adds no help pointer). --pause counts wherever it is on the line, before or
// after the bad flag, the last --pause or --pause=<bool> winning as in pflag;
// without it (or with a last --pause=false) nothing waits.
// Nothing is planned, asked or written in any of them.
func TestApprovePauseCoversTheCommandLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  func(id string) []string
		want  string
		pause bool
	}{
		{name: "no id", args: func(string) []string { return []string{"--pause"} }, want: "accepts 1 arg(s), received 0", pause: true},
		{name: "an extra argument", args: func(id string) []string { return []string{id, "more", "--pause"} }, want: "accepts 1 arg(s), received 2", pause: true},
		{name: "unknown flag after --pause", args: func(id string) []string { return []string{id, "--pause", "--yes"} }, want: "unknown flag: --yes", pause: true},
		{name: "unknown flag before --pause", args: func(id string) []string { return []string{id, "--yes", "--pause"} }, want: "unknown flag: --yes", pause: true},
		{name: "unknown shorthand before --pause=true", args: func(id string) []string { return []string{"-y", id, "--pause=true"} }, want: "unknown shorthand flag: 'y' in -y", pause: true},
		{name: "a bad --pause value", args: func(id string) []string { return []string{id, "--pause=maybe"} }, want: `invalid argument "maybe" for "--pause" flag`},
		{name: "unknown flag, --pause=false", args: func(id string) []string { return []string{id, "--expect-plan=x", "--pause=false"} }, want: "unknown flag: --expect-plan"},
		{name: "unknown flag, --pause after --", args: func(id string) []string { return []string{id, "--yes", "--", "--pause"} }, want: "unknown flag: --yes"},
		{name: "no id, no --pause", args: func(string) []string { return nil }, want: "accepts 1 arg(s), received 0"},
		{name: "unknown flag, no --pause", args: func(id string) []string { return []string{id, "--yes"} }, want: "unknown flag: --yes"},
		// The last --pause wins, as in pflag, also past the bad flag.
		{name: "--pause, then --pause=false, unknown flag", args: func(id string) []string { return []string{id, "--pause", "--pause=false", "--yes"} }, want: "unknown flag: --yes"},
		{name: "--pause, unknown flag, then --pause=false", args: func(id string) []string { return []string{id, "--pause", "--yes", "--pause=false"} }, want: "unknown flag: --yes"},
		{name: "--pause=false, then --pause, unknown flag", args: func(id string) []string { return []string{id, "--pause=false", "--pause", "--yes"} }, want: "unknown flag: --yes", pause: true},
		{name: "unknown flag, --pause=false, then --pause", args: func(id string) []string { return []string{id, "--yes", "--pause=false", "--pause"} }, want: "unknown flag: --yes", pause: true},
		{name: "no id, --pause=false, then --pause", args: func(string) []string { return []string{"--pause=false", "--pause"} }, want: "accepts 1 arg(s), received 0", pause: true},
		{name: "no id, --pause, then --pause=false", args: func(string) []string { return []string{"--pause", "--pause=false"} }, want: "accepts 1 arg(s), received 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPendingWorld(t)
			r := p.request(namesSpec("jq"))
			p.r.queries = nil
			before := p.storeBytes()
			res := p.run(append([]string{"pending", "approve"}, tc.args(r.ID)...)...)
			if res.code != exitcode.Refused {
				t.Fatalf("code %d %v, want 2", res.code, res.err)
			}
			if tc.pause {
				if p.pauses != 1 || !strings.HasSuffix(res.stderr, "PAUSED\n") {
					t.Fatalf("%d pauses:\n%s", p.pauses, res.stderr)
				}
				if i, j := strings.Index(res.stderr, tc.want), strings.Index(res.stderr, "PAUSED"); i < 0 || j < i {
					t.Fatalf("the error was not printed before the pause:\n%s", res.stderr)
				}
				if res.err.(interface{ Unwrap() error }).Unwrap() != nil {
					t.Fatalf("the error would be printed again after the pause: %v", res.err)
				}
				if strings.HasPrefix(tc.want, "accepts") && !strings.Contains(res.stderr, "(see envmgr packages pending approve --help)") {
					t.Fatalf("no help pointer:\n%s", res.stderr)
				}
			} else {
				if p.pauses != 0 || strings.Contains(res.stderr, "PAUSED") {
					t.Fatalf("waited without --pause:\n%s", res.stderr)
				}
				if !strings.Contains(res.msg(), tc.want) || (strings.HasPrefix(tc.want, "accepts") && !strings.Contains(res.msg(), "(see envmgr packages pending approve --help)")) {
					t.Fatalf("error %q, want %q", res.msg(), tc.want)
				}
			}
			if res.stdout != "" {
				t.Fatalf("stdout %q", res.stdout)
			}
			p.noProgram(tc.name)
			if p.serviceCalls != 0 || len(p.asked) != 0 || !bytes.Equal(before, p.storeBytes()) {
				t.Fatalf("went on: %d service calls, asked %q, store changed %v", p.serviceCalls, p.asked, !bytes.Equal(before, p.storeBytes()))
			}
		})
	}
}

// pauseAsked reads a line the way pflag would: the last --pause or
// --pause=<bool> before "--" wins, and a value that is not a bool changes
// nothing.
func TestPauseAskedLastOneWins(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"--pause --pause=false --yes", false},
		{"--pause=false --pause", true},
		{"--pause --yes --pause=false", false},
		{"--pause=false --yes --pause=1", true},
		{"--pause --pause=maybe", true},
		{"--pause=false --pause=maybe", false},
		{"--yes --pause -- --pause=false", true},
		{"--yes -- --pause", false},
		{"id --yes", false},
	} {
		if got := pauseAsked(strings.Fields(tc.line)); got != tc.want {
			t.Errorf("pauseAsked(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// --help and -h still print the command's help on stdout (exit 0), with
// --pause among its flags, and never wait or check anything; a well-formed
// line with --pause before the id is the approval as before.
func TestApproveHelpAndFlagOrder(t *testing.T) {
	p := newPendingWorld(t)
	for _, h := range [][]string{{"--help"}, {"-h"}, {"--help", "--pause"}} {
		res := p.run(append([]string{"pending", "approve"}, h...)...)
		if res.code != 0 || !strings.Contains(res.stdout, "Review a package request a parent sent and install it if you answer yes.") ||
			!strings.Contains(res.stdout, "--pause") || p.pauses != 0 || p.serviceCalls != 0 {
			t.Fatalf("%q: code %d, %d pauses, %d service calls\n%s", h, res.code, p.pauses, p.serviceCalls, res.stdout)
		}
	}
	r := p.request(namesSpec("jq"))
	p.yes(1)
	res := p.run("pending", "approve", "--pause", r.ID[:8])
	if res.code != 0 || p.pauses != 1 || !strings.HasSuffix(res.stderr, "PAUSED\n") {
		t.Fatalf("--pause first: code %d %q, %d pauses", res.code, res.msg(), p.pauses)
	}
	p.stateOf(r.ID, pkgrequest.StateFinished, "")
}
