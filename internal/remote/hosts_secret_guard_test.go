package remote

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// appliedSecretChild is a child whose profile "sec" (with references) has
// its hosts applied, next to a user group "lan" and a plain profile "plain".
func appliedSecretChild(t *testing.T) (Target, *profile.Store, string) {
	t.Helper()
	st, _ := secretChildStore(t)
	hf := tempHosts(t)
	mustNil(t, st.SetHost("plain", "203.0.113.9", "api.sec.local"))
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) {
		return d.Add("10.7.7.7", []string{"nas.lan", "tv.lan"}, "lan", false)
	})
	if _, err := hostsapply.Apply(st, hf, "sec", false); err != nil {
		t.Fatal(err)
	}
	return Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}, st, hf
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func localHostsEdit(t *testing.T, hf string, fn func(*hosts.Doc) (bool, error)) {
	t.Helper()
	if _, err := hosts.NewFile(hf).Update(false, fn); err != nil {
		t.Fatal(err)
	}
}

func writeState(t *testing.T, home, name string) {
	t.Helper()
	mustNil(t, os.WriteFile(hostsapply.StatePath(home), []byte(`{"profile":"`+name+`","appliedAt":"2026-01-01T00:00:00Z"}`), 0o600))
}

// secretHostsLeak reports whether an answer shows the secret profile's entries.
func secretHostsLeak(res Result) bool {
	text := res.Error
	if res.Hosts != nil {
		text += res.Hosts.Diff
	}
	return strings.Contains(text, "10.0.0.5") || strings.Contains(text, "api.sec.local")
}

// protectedGroupJobs are the parent jobs that would replace or remove the
// applied profile's group. A group toggle on a profile group is refused for
// every profile before the guard runs (C10 #11; TestParentCannotTouch...
// checks that refusal for the secret profile).
func protectedGroupJobs() []Job {
	var jobs []Job
	for _, dry := range []bool{true, false} {
		jobs = append(jobs,
			Job{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "plain", DryRun: dry}},
			Job{Op: OpHostsUnapply, Args: JobArgs{DryRun: dry}},
		)
	}
	return jobs
}

func assertProtected(t *testing.T, target Target, hf string, jobs []Job, wantMsg string) {
	t.Helper()
	before := readFile(t, hf)
	state, _ := os.ReadFile(hostsapply.StatePath(target.Store.Dir))
	for _, j := range jobs {
		res := ExecuteJob(target, j)
		if res.OK || res.Code != CodeSecretProfile || res.Hosts != nil || !strings.Contains(res.Error, wantMsg) {
			t.Fatalf("%s %+v: not refused: %+v", j.Op, j.Args, res)
		}
		if secretHostsLeak(res) {
			t.Fatalf("%s: refusal shows the secret profile's hosts: %q", j.Op, res.Error)
		}
	}
	if readFile(t, hf) != before {
		t.Fatalf("hosts file changed:\n%s", readFile(t, hf))
	}
	if now, _ := os.ReadFile(hostsapply.StatePath(target.Store.Dir)); string(now) != string(state) {
		t.Fatalf("applied state changed: %s", now)
	}
}

func TestParentCannotTouchAppliedSecretProfileHosts(t *testing.T) {
	target, _, hf := appliedSecretChild(t)
	assertProtected(t, target, hf, protectedGroupJobs(), "secret references")
	// The group toggle never reaches the guard: a parent may not switch any
	// profile group (C10 #11). The refusal does not show the group's entries.
	before := readFile(t, hf)
	for _, dry := range []bool{true, false} {
		res := ExecuteJob(target, Job{Op: OpHostsGroup, Args: JobArgs{Group: "profile:sec", Enable: boolp(false), DryRun: dry}})
		if res.OK || res.Hosts != nil || !strings.Contains(res.Error, "managed by `envmgr hosts apply`") || secretHostsLeak(res) {
			t.Fatalf("group toggle on profile:sec (dry run %v): %+v", dry, res)
		}
	}
	if readFile(t, hf) != before {
		t.Fatalf("hosts file changed:\n%s", readFile(t, hf))
	}
}

// The group name alone protects it, whatever hosts-applied.json says.
func TestProtectedGroupWhenStateDisagrees(t *testing.T) {
	for _, state := range []string{"plain", "", "garbage"} {
		target, st, hf := appliedSecretChild(t)
		writeState(t, st.Dir, state)
		if state == "garbage" {
			mustNil(t, os.WriteFile(hostsapply.StatePath(st.Dir), []byte("{"), 0o600))
		}
		assertProtected(t, target, hf, protectedGroupJobs(), "secret references")
	}
}

// The state alone protects the record of a secret profile being applied,
// even when its group is no longer in the file.
func TestProtectedAppliedStateWithoutGroup(t *testing.T) {
	target, _, hf := appliedSecretChild(t)
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) { return d.RemoveProfileGroups(), nil })
	jobs := []Job{
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "plain"}},
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "plain", DryRun: true}},
		{Op: OpHostsUnapply},
	}
	assertProtected(t, target, hf, jobs, "secret references")
	// Edits that do not rewrite the record stay allowed.
	if res := ExecuteJob(target, Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.9", Hostnames: []string{"new.lan"}}}); !res.OK {
		t.Fatalf("add: %+v", res)
	}
}

// An applied profile that cannot be read might have references: fail closed.
func TestUnreadableAppliedProfileFailsClosed(t *testing.T) {
	target, st, hf := appliedSecretChild(t)
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) {
		return d.ApplyProfile("bad", []hosts.Entry{{IP: "10.0.0.6", Hostnames: []string{"bad.local"}}})
	})
	mustNil(t, os.WriteFile(filepath.Join(st.Dir, "profiles", "bad.json"), []byte(`{"name":"bad","vars":{`), 0o600))
	writeState(t, st.Dir, "bad")
	jobs := []Job{
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "plain", DryRun: true}},
		{Op: OpHostsUnapply},
	}
	assertProtected(t, target, hf, jobs, "cannot be read")
}

// Edits that leave the protected group alone work, and their diff never
// shows its entries.
func TestAllowedHostsEditsHideProtectedEntries(t *testing.T) {
	target, _, hf := appliedSecretChild(t)
	jobs := []Job{
		{Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.9", Hostnames: []string{"new.lan"}, DryRun: true}},
		{Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.9", Hostnames: []string{"new.lan"}}},
		{Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.8", Hostnames: []string{"x.lan"}, Group: "lan"}},
		{Op: OpHostsRemove, Args: JobArgs{Hostnames: []string{"tv.lan"}, DryRun: true}},
		{Op: OpHostsRemove, Args: JobArgs{Hostnames: []string{"tv.lan"}}},
		{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false), DryRun: true}},
		{Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false)}},
	}
	for _, j := range jobs {
		res := ExecuteJob(target, j)
		if !res.OK || res.Hosts == nil || !res.Hosts.Changed || res.Hosts.Diff == "" {
			t.Fatalf("%s %+v: %+v", j.Op, j.Args, res)
		}
		if secretHostsLeak(res) {
			t.Fatalf("%s: diff shows the secret profile's hosts:\n%s", j.Op, res.Hosts.Diff)
		}
	}
	now := readFile(t, hf)
	for _, want := range []string{"10.0.0.5 api.sec.local", "# group: profile:sec", "10.9.9.9 new.lan", "# 10.7.7.7 nas.lan"} {
		if !strings.Contains(now, want) {
			t.Fatalf("hosts file lacks %q:\n%s", want, now)
		}
	}
	// hosts.list shows the file as it is (world-readable, granted).
	if res := ExecuteJob(target, Job{Op: OpHostsList}); !res.OK || res.Hosts == nil || len(res.Hosts.Groups) != 3 {
		t.Fatalf("list %+v", res)
	}
}

// Without references anywhere every hosts operation answers exactly what the
// local code gives.
func TestHostsEditsWithoutSecretsUnchanged(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	hf := tempHosts(t)
	mustNil(t, st.SetHost("a", "10.0.0.1", "a.local"))
	mustNil(t, st.SetHost("b", "10.0.0.2", "b.local"))
	localHostsEdit(t, hf, func(d *hosts.Doc) (bool, error) { return d.Add("10.7.7.7", []string{"nas.lan"}, "lan", false) })
	if _, err := hostsapply.Apply(st, hf, "a", false); err != nil {
		t.Fatal(err)
	}
	target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}
	// The group toggle uses the user group: a parent may not switch a profile
	// group (C10 #11).
	local := map[string]func(*hosts.Doc) (bool, error){
		OpHostsAdd:    func(d *hosts.Doc) (bool, error) { return d.Add("10.9.9.9", []string{"new.lan"}, "", false) },
		OpHostsRemove: func(d *hosts.Doc) (bool, error) { return d.Remove("nas.lan", "") },
		OpHostsGroup:  func(d *hosts.Doc) (bool, error) { return d.SetGroupEnabled("lan", false) },
	}
	remote := map[string]Job{
		OpHostsAdd:    {Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.9", Hostnames: []string{"new.lan"}, DryRun: true}},
		OpHostsRemove: {Op: OpHostsRemove, Args: JobArgs{Hostnames: []string{"nas.lan"}, DryRun: true}},
		OpHostsGroup:  {Op: OpHostsGroup, Args: JobArgs{Group: "lan", Enable: boolp(false), DryRun: true}},
	}
	for op, j := range remote {
		want, err := hosts.NewFile(hf).Update(true, local[op])
		mustNil(t, err)
		res := ExecuteJob(target, j)
		if !res.OK || res.Hosts.Diff != want.Diff || res.Hosts.Changed != want.Changed {
			t.Fatalf("%s: %+v, want %+v", op, res, want)
		}
	}
	want, err := hostsapply.Apply(st, hf, "b", true)
	mustNil(t, err)
	if res := ExecuteJob(target, Job{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "b", DryRun: true}}); !res.OK || res.Hosts.Diff != want.Diff {
		t.Fatalf("apply-profile dry run: %+v, want %q", res, want.Diff)
	}
	if res := ExecuteJob(target, Job{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "b"}}); !res.OK || !strings.Contains(readFile(t, hf), "10.0.0.2 b.local") {
		t.Fatalf("apply-profile: %+v", res)
	}
	if res := ExecuteJob(target, Job{Op: OpHostsUnapply}); !res.OK || len(res.Hosts.Applied) != 1 || res.Hosts.Applied[0] != "b" {
		t.Fatalf("unapply: %+v", res)
	}
	if stt, _ := hostsapply.ReadState(st.Dir); stt.Profile != "" {
		t.Fatalf("state after unapply: %+v", stt)
	}
}

// A reference added locally while parent hosts jobs run is never bypassed:
// once the local write is done, every later job touching the group is
// refused. Lock order store -> hosts file, so local hosts edits (hosts lock
// only) and local profile writes (store lock only) cannot deadlock with it.
func TestHostsGuardConcurrentWithLocalWrites(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	hf := tempHosts(t)
	mustNil(t, st.SetHost("dev", "10.0.0.5", "api.sec.local"))
	mustNil(t, st.SetHost("other", "10.0.0.6", "other.local"))
	if _, err := hostsapply.Apply(st, hf, "dev", false); err != nil {
		t.Fatal(err)
	}
	target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		addLan := func(d *hosts.Doc) (bool, error) { return d.Add("10.7.7.7", []string{"nas.lan"}, "lan", false) }
		for i := 0; i < 10; i++ {
			_, herr := hosts.NewFile(hf).Update(false, addLan)
			if err := errors.Join(herr, st.SetVar("other", "A", "1")); err != nil {
				t.Error(err)
			}
		}
		if err := st.SetSecret("dev", "API_KEY", testRef); err != nil {
			t.Error(err)
		}
	}()
	done := make(chan struct{})
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			// unapply and apply-profile rewrite dev's group under the guard
			// (a parent can no longer switch it with hosts.group, C10 #11).
			if i%2 == 0 {
				_ = ExecuteJob(target, Job{Op: OpHostsUnapply})
			} else {
				_ = ExecuteJob(target, Job{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "dev"}})
			}
			_ = ExecuteJob(target, Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.9.9.9", Hostnames: []string{"new.lan"}}})
		}
	}()
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("deadlock: jobs and local writes did not finish")
	}
	before := readFile(t, hf)
	for _, j := range []Job{{Op: OpHostsUnapply}, {Op: OpHostsApplyProfile, Args: JobArgs{Profile: "dev"}}, {Op: OpHostsApplyProfile, Args: JobArgs{Profile: "dev", DryRun: true}}} {
		if res := ExecuteJob(target, j); res.OK && res.Hosts != nil && res.Hosts.Changed {
			t.Fatalf("%s after the local reference: %+v", j.Op, res)
		}
	}
	if readFile(t, hf) != before {
		t.Fatal("hosts file changed after the local reference")
	}
}
