package agent

// Admin panel phase G, section 4.4 and section 9 group 3: `envmgr agent
// allow config` (the disclosure, the parent's label escaped, the success
// line, an older hub) and `envmgr agent deny config` (the sources a parent
// already set stay). The texts never fall back to the dotfiles or packages
// words. The parent is a fake over pinned TLS (httptest), the agent folder a
// temp folder.

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// otherGrantWords are words of the dotfiles and packages texts that a config
// text must not hold.
var otherGrantWords = []string{"dotfiles", "package"}

func noOtherGrantWords(t *testing.T, what, s string) {
	t.Helper()
	for _, w := range otherGrantWords {
		if strings.Contains(strings.ToLower(s), w) {
			t.Errorf("%s talks about %s:\n%s", what, w, s)
		}
	}
}

// The config disclosure: what the parent may then do, what follows for a
// source it sets, what it can never do, what it already could, the
// read-only note and the undo; the question names the parent and the
// config-server sources. Declined, nothing is sent or written.
func TestAllowConfigDisclosure(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub-one")
	b.Role = remote.RoleReadOnly
	dir := bound(t, b)
	before := bindingBytes(t, dir)
	tty := &fakeTTY{terminal: true, answer: false}
	out, errOut, err := run(t, tty.deps(dir), "agent", "allow", "config")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Parent "hub-one"`, "with role ro", "If you allow config-server sources",
		"point any profile on this machine at a config server", "an https URL",
		"plain http only to the loopback address 127.x.x.x or [::1]", "written as", "numbers",
		"choose its app and env, and create a profile for it",
		"replace a source it set, and remove any profile's source (local", "overrides stay",
		"put its own source", "where yours was",
		"exactly", "that server, app and env", "`envmgr config login <app>/<env> --server <url>`",
		"never with", "$ENVMGR_CONFIG_API_KEY, never with a server-wide key",
		"`envmgr config accept <profile>`", "asked again after every change the",
		"nothing is fetched and activation fails with a message", "nothing is fetched when the parent sets a source",
		"prompt hook", "`envmgr follow`", "the tray", "machine-wide selection",
		"receive, send or store an API key", "receive a value from the config server",
		"variable names, key state", "error codes",
		"PROMPT_COMMAND or BASH_ENV", "runs commands as you", "the API keys stored on this machine",
		"SSL_CERT_FILE", "SSL_CERT_DIR, HTTPS_PROXY", "hosts entry",
		"allow this only for a parent you trust with your shell",
		"read-only role", "can set or remove no source",
		"`envmgr agent deny config`", "panel", "sources already set stay until",
		"`envmgr config detach <profile>`",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("disclosure lacks %q:\n%s", want, errOut)
		}
	}
	noOtherGrantWords(t, "the config disclosure", errOut)
	if len(tty.asked) != 1 || tty.asked[0] != `Allow parent "hub-one" to set and remove the config-server sources of this machine's profiles?` {
		t.Fatalf("question %q", tty.asked)
	}
	if got := strings.Join(tty.did(), ","); got != "terminal,discard,confirm" {
		t.Fatalf("steps %s", got)
	}
	if out != "" || len(p.announced()) != 0 || !bytes.Equal(before, bindingBytes(t, dir)) || !strings.Contains(errOut, "Not allowed; nothing was sent or changed.") {
		t.Fatalf("declined: stdout %q, %d announces, stderr %q", out, len(p.announced()), errOut)
	}

	// A read-write parent: no read-only note.
	dir = bound(t, p.binding("hub-two"))
	_, errOut, _ = run(t, (&fakeTTY{terminal: true}).deps(dir), "agent", "allow", "config")
	if strings.Contains(errOut, "read-only role") {
		t.Fatalf("read-write parent:\n%s", errOut)
	}
}

// No terminal: nothing is asked, sent or written.
func TestAllowConfigNeedsATerminal(t *testing.T) {
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	_, _, err := run(t, (&fakeTTY{terminal: false, answer: true}).deps(dir), "agent", "allow", "config")
	if err == nil || !strings.Contains(err.Error(), "needs a terminal") || len(p.announced()) != 0 || !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatalf("no terminal: %v", err)
	}
}

// The yes path: the parent is told (cap config, allowed), the allowance is
// recorded after its 204, and the success line is the config one.
func TestAllowConfigYes(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding("hub")
	dir := bound(t, b)
	out, errOut, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "config")
	if err != nil {
		t.Fatalf("allow: %v (%s)", err, errOut)
	}
	got := p.announced()
	if len(got) != 1 || got[0].Cap != remote.CapConfig || !got[0].Allowed || got[0].auth != "Bearer "+b.Credential {
		t.Fatalf("announces %+v", got)
	}
	nb := loadBound(t, dir)
	if !nb.Allows(remote.CapConfig) || nb.Allows(remote.CapDotfiles) || nb.Allows(remote.CapPackages) {
		t.Fatalf("allowances %+v", nb.Allowed)
	}
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	for _, want := range []string{
		`Allowed: parent "hub" may now set and remove the config-server sources of this machine's profiles (since `,
		"). A source it sets fetches nothing until you accept the profile with `envmgr config accept <profile>` and store a key for exactly its app/env.\n",
		"Undo it with `envmgr agent deny config`.",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	noOtherGrantWords(t, "the config texts", errOut)
}

// A parent label with escapes is printed escaped in the config disclosure,
// the question, the success line and the deny lines.
func TestAllowConfigEscapesTheLabel(t *testing.T) {
	p := newFakeParent(t)
	b := p.binding(hostileLabel)
	b.Name = "kid\x1b[31m"
	dir := bound(t, b)
	tty := &fakeTTY{terminal: true, answer: false}
	_, errOut, err := run(t, tty.deps(dir), "agent", "allow", "config")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "the config disclosure", errOut)
	if strings.Contains(errOut, "\x1b[31m") {
		t.Errorf("the name was printed unescaped: %q", errOut)
	}
	if len(tty.asked) != 1 {
		t.Fatal("no question")
	}
	checkEscaped(t, "the config question", tty.asked[0])
	_, errOut, err = run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "config")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "the config success line", errOut)
	_, errOut, err = run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "config")
	if err != nil {
		t.Fatal(err)
	}
	checkEscaped(t, "deny config", errOut)
}

// A phase F hub knows /v1/agent/caps but not the config grant and answers
// 400: that is an older parent (the update text), and nothing is written. A
// 404 (a hub before phase E) is an older parent too. The same 400 for
// dotfiles stays a plain, escaped refusal.
func TestAllowConfigOlderHub(t *testing.T) {
	p := newFakeParent(t)
	p.set(func(p *fakeParent) {
		p.capsStatus, p.errText = http.StatusBadRequest, "only a capability the child allows itself (dotfiles or packages) can be set here\x1b[2J"
	})
	dir := bound(t, p.binding("hub"))
	before := bindingBytes(t, dir)
	_, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "config")
	if !errors.Is(err, remote.ErrParentTooOld) || err.Error() != "the parent runs an older envmgr; update it first" {
		t.Fatalf("allow config on a phase F hub: %v", err)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("parent.json was written")
	}
	_, _, err = run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "dotfiles")
	if err == nil || errors.Is(err, remote.ErrParentTooOld) || !strings.Contains(err.Error(), "the allowance was not recorded on this machine") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("allow dotfiles on a 400: %v", err)
	}
	p.set(func(p *fakeParent) { p.capsStatus = http.StatusNotFound })
	if _, _, err := run(t, (&fakeTTY{terminal: true, answer: true}).deps(dir), "agent", "allow", "config"); !errors.Is(err, remote.ErrParentTooOld) {
		t.Fatalf("404: %v", err)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("parent.json was written")
	}
}

// allowError: a 400 is an older parent for every grant but dotfiles.
func TestAllowErrorMapsA400ForEveryGrantButDotfiles(t *testing.T) {
	bad := &remote.APIError{Status: http.StatusBadRequest, Message: "no"}
	for _, c := range remote.LocalCaps {
		err := allowError(c, bad)
		if c == remote.CapDotfiles {
			if errors.Is(err, remote.ErrParentTooOld) {
				t.Fatalf("dotfiles: %v", err)
			}
			continue
		}
		if !errors.Is(err, remote.ErrParentTooOld) {
			t.Fatalf("%s: %v", c, err)
		}
	}
}

// deny config: the allowance goes, the line names the config-server
// sources, and the sources already set stay (nothing to cancel). The
// parent-could-not-be-told and older-parent lines name config jobs.
func TestDenyConfig(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		down       bool
		is         error
		wantStderr string
	}{
		{name: "told", wantStderr: "The parent was told."},
		{name: "parent down", down: true, wantStderr: "; it drops its copy of the grant at the first config-server source change this machine refuses."},
		{name: "older parent", status: http.StatusNotFound, wantStderr: "The parent runs an older envmgr, which has no config-server sources."},
		{name: "revoked", status: http.StatusUnauthorized, is: remote.ErrRevoked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeParent(t)
			p.set(func(p *fakeParent) { p.capsStatus = tc.status })
			b := p.binding("hub")
			b.Allowed = []remote.LocalAllowance{{Cap: remote.CapConfig, Since: time.Now().Add(-time.Hour).UTC()}, {Cap: remote.CapDotfiles, Since: time.Now().Add(-time.Hour).UTC()}}
			dir := bound(t, b)
			if tc.down {
				p.srv.Close()
			}
			out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "config")
			if tc.is != nil {
				if !errors.Is(err, tc.is) {
					t.Fatalf("deny: %v, want %v", err, tc.is)
				}
			} else if err != nil {
				t.Fatalf("deny: %v", err)
			}
			nb := loadBound(t, dir)
			if nb.Allows(remote.CapConfig) || !nb.Allows(remote.CapDotfiles) {
				t.Fatalf("allowances %+v", nb.Allowed)
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			for _, want := range []string{
				`Denied: the local config allowance was removed; parent "hub" can no longer set or remove the config-server sources of this machine's profiles.`,
				"Sources it already set stay until you remove them with `envmgr config detach <profile>`.",
				tc.wantStderr,
			} {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q:\n%s", want, errOut)
				}
			}
			noOtherGrantWords(t, "deny config", errOut)
		})
	}
	// Not allowed: nothing to remove, and the line about the sources still
	// comes.
	p := newFakeParent(t)
	dir := bound(t, p.binding("hub"))
	_, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "deny", "config")
	if err != nil || !strings.Contains(errOut, "config was not allowed on this machine; nothing to remove here.") || !strings.Contains(errOut, "Sources it already set stay") {
		t.Fatalf("not allowed: %v %q", err, errOut)
	}
}

// The words of each grant: the config ones for config, never a dotfiles or
// packages word; the others unchanged.
func TestCapTextsForConfig(t *testing.T) {
	if got := capWhat(remote.CapConfig); got != "set or remove the config-server sources of this machine's profiles" {
		t.Fatalf("capWhat %q", got)
	}
	if got := capJob(remote.CapConfig); got != "config-server source change" {
		t.Fatalf("capJob %q", got)
	}
	if got := capFeature(remote.CapConfig); got != "config-server sources" {
		t.Fatalf("capFeature %q", got)
	}
	if capWhat(remote.CapDotfiles) != "control the dotfiles of this machine" || capJob(remote.CapPackages) != "package request" || capFeature(remote.CapDotfiles) != "dotfiles control" {
		t.Fatal("the dotfiles or packages words changed")
	}
	text, q, ok := disclosure(remote.CapConfig, &remote.Binding{Parent: "p", Role: remote.RoleReadWrite})
	if !ok || text == "" || q == "" {
		t.Fatal("no config disclosure")
	}
	if _, _, ok := disclosure("hosts", &remote.Binding{}); ok {
		t.Fatal("a disclosure for hosts")
	}
}

// The help of allow and deny names the config grant.
func TestAllowDenyHelpNamesConfig(t *testing.T) {
	root := &cobra.Command{Use: "envmgr"}
	newCommand(&context.EnvContext{}, root, deps{})
	allow, _, err := root.Find([]string{"agent", "allow"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(allow.Use, "config") || !strings.Contains(allow.Short, "config-server sources") {
		t.Errorf("allow use %q short %q", allow.Use, allow.Short)
	}
	for _, want := range []string{"config     set and remove the config-server sources", "`envmgr config accept <profile>`", "`envmgr config login --profile <profile>`", "`envmgr agent deny config`"} {
		if !strings.Contains(allow.Long, want) {
			t.Errorf("allow help lacks %q:\n%s", want, allow.Long)
		}
	}
	deny, _, _ := root.Find([]string{"agent", "deny"})
	if !strings.Contains(deny.Use, "config") || !strings.Contains(deny.Long, "deny config") || !strings.Contains(deny.Long, "`envmgr config detach <profile>`") {
		t.Errorf("deny help:\n%s", deny.Long)
	}
}
