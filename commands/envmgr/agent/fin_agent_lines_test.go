package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// `envmgr agent run` says what an allowed packages grant means for this
// agent, in the dotfiles lines' style: requests a person here approves, only
// the options with a read-only binding, or refused because the agent is
// privileged. With both grants allowed it names both; without the packages
// grant it names none.
func TestAgentRunSaysWhatThePackagesGrantDoes(t *testing.T) {
	const (
		rw        = "this parent may ask this machine for packages; nothing is installed until you approve a request here with `envmgr packages pending approve` (`envmgr agent deny packages` to undo)"
		ro        = "this parent may only see the package groups and catalog names here, as the binding is read-only; it cannot ask for packages (`envmgr agent deny packages` to undo)"
		refused   = "package requests are allowed here, but this agent runs as root, elevated or as a service, so it refuses every package request"
		dotfiles  = "this parent may check, pull, link and unlink the registered dotfiles repository"
		anyPkgRef = "package"
	)
	for _, tc := range []struct {
		name       string
		caps       []string
		privileged bool
		readOnly   bool
		want       []string
		not        []string
	}{
		{name: "not allowed", not: []string{anyPkgRef}},
		{name: "dotfiles only", caps: []string{remote.CapDotfiles}, want: []string{dotfiles}, not: []string{anyPkgRef}},
		{name: "allowed", caps: []string{remote.CapPackages}, want: []string{rw}, not: []string{ro, refused, "dotfiles"}},
		{name: "allowed, read-only", caps: []string{remote.CapPackages}, readOnly: true, want: []string{ro}, not: []string{rw, refused}},
		{name: "allowed but privileged", caps: []string{remote.CapPackages}, privileged: true, want: []string{refused}, not: []string{rw, ro}},
		{name: "both allowed", caps: []string{remote.CapDotfiles, remote.CapPackages}, want: []string{dotfiles, rw}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			got := stubLoop(t, tc.privileged)
			p := newFakeParent(t)
			b := p.binding("hub")
			if tc.readOnly {
				b.Role = remote.RoleReadOnly
			}
			since := time.Now().Add(-time.Hour).UTC()
			for _, c := range tc.caps {
				b.Allowed = append(b.Allowed, remote.LocalAllowance{Cap: c, Since: since})
			}
			dir := bound(t, b)
			out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "run")
			if err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 || out != "" {
				t.Fatalf("agent runs %d, stdout %q", len(*got), out)
			}
			lines := strings.Split(errOut, "\n")
			for _, w := range tc.want {
				found := false
				for _, l := range lines {
					found = found || strings.HasPrefix(l, w)
				}
				if !found {
					t.Fatalf("stderr %q has no line %q", errOut, w)
				}
			}
			for _, n := range tc.not {
				// the connect line names neither grant
				for _, l := range lines {
					if !strings.HasPrefix(l, "connecting to parent") && strings.Contains(l, n) {
						t.Fatalf("stderr line %q has %q", l, n)
					}
				}
			}
		})
	}
}
