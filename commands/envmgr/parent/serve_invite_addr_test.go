package parent

import (
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// --addr-public goes into every invite made without its own address.
func TestServeAddrPublicReachesInvites(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	s := startServe(t, "--addr-public", "hub.example:7777")
	s.waitFor(t, "invites tell children to dial hub.example:7777")
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "hub.example:7777"},
		{[]string{"--addr-public", "other.example:7000"}, "other.example:7000"},
	} {
		out, _, err := run(t, append([]string{"parent", "invite"}, c.args...)...)
		if err != nil {
			t.Fatal(err)
		}
		jc, err := agent.DecodeJoinCode(strings.TrimPrefix(strings.TrimSpace(out), "envmgr join "))
		if err != nil {
			t.Fatal(err)
		}
		if jc.Addr != c.want {
			t.Errorf("%v: the code dials %q, want %q", c.args, jc.Addr, c.want)
		}
	}
}

func TestServeAddrPublicRefusals(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, addr := range []string{"hub.example", ":7777", "hub.example:0", "0.0.0.0:7777", "[::]:7777"} {
		if _, _, err := run(t, "parent", "serve", "--addr", "127.0.0.1:0", "--addr-public", addr); err == nil || !strings.Contains(err.Error(), "--addr-public") {
			t.Errorf("%q: %v", addr, err)
		}
	}
}
