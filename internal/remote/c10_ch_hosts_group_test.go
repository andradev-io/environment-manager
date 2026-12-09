package remote

import (
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// c10chAppliedChild is a child whose plain profile "dev" has its hosts
// applied (group profile:dev), next to the user group "lan".
func c10chAppliedChild(t *testing.T) (Target, string) {
	t.Helper()
	st := &profile.Store{Dir: t.TempDir()}
	hf := tempHosts(t)
	mustNil(t, st.SetHost("dev", "10.0.0.1", "app.local"))
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) {
		return d.Add("10.7.7.7", []string{"nas.lan"}, "lan", false)
	})
	if _, err := hostsapply.Apply(st, hf, "dev", false); err != nil {
		t.Fatal(err)
	}
	return Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}, hf
}

// TestC10ParentCannotToggleProfileGroup (C10 #11): a parent job may not switch
// a profile group (profile:<name>) off or on. Such a group belongs to hosts
// apply and unapply, which the panel keeps session-only behind a TOTP
// re-check; the group toggle needs neither, so it would bypass them. The
// child's Job.Validate refuses it with the text every other edit of a
// profile group gets (hosts.CheckGroup), dry run included, and nothing
// changes: not the hosts file, not hosts-applied.json. A user group is still
// switched, and the earlier checks keep their answers.
func TestC10ParentCannotToggleProfileGroup(t *testing.T) {
	_, want := hosts.CheckGroup("profile:dev")
	if want == nil {
		t.Fatal("hosts.CheckGroup accepts a profile group")
	}
	target, hf := c10chAppliedChild(t)
	before := readFile(t, hf)
	if !strings.Contains(before, "# group: profile:dev") {
		t.Fatalf("fixture: profile dev not applied:\n%s", before)
	}
	state, err := os.ReadFile(hostsapply.StatePath(target.Store.Dir))
	mustNil(t, err)
	for _, enable := range []bool{false, true} {
		for _, dry := range []bool{false, true} {
			j := Job{Op: OpHostsGroup, Args: JobArgs{Group: "profile:dev", Enable: boolp(enable), DryRun: dry}}
			if err := j.Validate(); err == nil || err.Error() != want.Error() {
				t.Fatalf("Validate(enable=%v dry=%v): %v, want %q", enable, dry, err, want)
			}
			res := ExecuteJob(target, j)
			if res.OK || res.Hosts != nil || res.Error != want.Error() {
				t.Fatalf("ExecuteJob(enable=%v dry=%v): %+v", enable, dry, res)
			}
		}
	}
	if got := readFile(t, hf); got != before {
		t.Fatalf("hosts file changed:\n%s", got)
	}
	if now, _ := os.ReadFile(hostsapply.StatePath(target.Store.Dir)); string(now) != string(state) {
		t.Fatalf("hosts-applied.json changed: %s", now)
	}

	// A user group is still switched.
	if res := ExecuteJob(target, Job{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false)}}); !res.OK || res.Hosts == nil || !res.Hosts.Changed {
		t.Fatalf("disable lan: %+v", res)
	}
	// The checks before this one answer as they did.
	for _, c := range []struct {
		job  Job
		want string
	}{
		{Job{Op: OpHostsGroup, Args: JobArgs{Enable: boolp(true)}}, `invalid group name ""`},
		{Job{Op: OpHostsGroup, Args: JobArgs{Group: "profile:../x", Enable: boolp(true)}}, `invalid group name "profile:../x"`},
		{Job{Op: OpHostsGroup, Args: JobArgs{Group: "lan"}}, "missing enable/disable"},
	} {
		if err := c.job.Validate(); err == nil || err.Error() != c.want {
			t.Fatalf("Validate %+v: %v, want %q", c.job.Args, err, c.want)
		}
	}

	// Local edits do not go through Job.Validate: `envmgr hosts group` on the
	// machine itself still switches the profile group.
	if _, err := hosts.NewFile(hf).Update(false, func(d *hosts.Doc) (bool, error) { return d.SetGroupEnabled("profile:dev", false) }); err != nil {
		t.Fatalf("local disable of profile:dev: %v", err)
	}
	if !strings.Contains(readFile(t, hf), "# group: profile:dev (disabled)") {
		t.Fatalf("local disable did not switch the group:\n%s", readFile(t, hf))
	}
}

// TestC10HubRefusesProfileGroupToggle (C10 #11): the hub runs the same
// Job.Validate before it queues a job, so a group toggle on a profile group
// never reaches the child; the CLI (`envmgr parent hosts <agent> group
// ...`) gets the refusal text, and the child's hosts file stays as it was.
func TestC10HubRefusesProfileGroupToggle(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.inviteCaps(t, "kid", RoleReadWrite, CapHosts), "")
	mustNil(t, c.store.SetHost("dev", "10.0.0.1", "app.local"))
	hf := tempHosts(t)
	if _, err := hostsapply.Apply(c.store, hf, "dev", false); err != nil {
		t.Fatal(err)
	}
	c.runHosts(t, e, hf)
	before := readFile(t, hf)
	_, want := hosts.CheckGroup("profile:dev")
	for _, dry := range []bool{false, true} {
		_, err := e.admin.Relay("kid", Job{Op: OpHostsGroup, Args: JobArgs{Group: "profile:dev", Enable: boolp(false), DryRun: dry}})
		if err == nil || err.Error() != want.Error() {
			t.Fatalf("relay (dry=%v): %v, want %q", dry, err, want)
		}
	}
	if got := readFile(t, hf); got != before {
		t.Fatalf("hosts file changed:\n%s", got)
	}
	// A user group still goes through.
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) { return d.Add("10.7.7.7", []string{"nas.lan"}, "lan", false) })
	relayOK(t, e, "kid", Job{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false)}})
}
