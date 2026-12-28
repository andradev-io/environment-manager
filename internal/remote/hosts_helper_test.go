package remote

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// helped returns an agent's target whose hosts edits go through a helper with
// target own, and what ends the helper.
func helped(t *testing.T, agent, own Target) (Target, func() error) {
	t.Helper()
	jobsR, jobsW := io.Pipe()
	resR, resW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := ServeHosts(jobsR, resW, own)
		_ = resW.Close()
		_ = jobsR.Close()
		done <- err
	}()
	agent.HostsHelper = NewHostsHelper(resR, jobsW)
	end := func() error { _ = jobsW.Close(); return <-done }
	return agent, end
}

func hostsTarget(t *testing.T) Target {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts")
	if err := os.WriteFile(path, []byte("127.0.0.1 localhost\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Target{Store: &profile.Store{Dir: dir}, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: path}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var addJob = Job{ID: "1", Op: OpHostsAdd, Args: JobArgs{IP: "10.0.0.5", Hostnames: []string{"api.dev.local"}}}

func TestHostsHelperEditsForTheAgent(t *testing.T) {
	own := hostsTarget(t)
	// The agent itself has no such file, so only the helper can have made it.
	agentSide := own
	agentSide.HostsFile = filepath.Join(t.TempDir(), "none", "hosts")
	target, end := helped(t, agentSide, own)
	dry := addJob
	dry.Args.DryRun = true
	if r := ExecuteJob(target, dry); !r.OK || !r.Hosts.Changed || !strings.Contains(r.Hosts.Diff, "api.dev.local") || strings.Contains(read(t, own.HostsFile), "api.dev.local") {
		t.Fatalf("dry run: %+v", r)
	}
	if r := ExecuteJob(target, addJob); !r.OK || !samePath(r.Hosts.Path, own.HostsFile) || !strings.Contains(read(t, own.HostsFile), "api.dev.local") {
		t.Fatalf("add: %+v", r)
	}
	remove := Job{ID: "2", Op: OpHostsRemove, Args: JobArgs{Hostnames: []string{"api.dev.local"}}}
	if r := ExecuteJob(target, remove); !r.OK || strings.Contains(read(t, own.HostsFile), "api.dev.local") {
		t.Fatalf("remove: %+v", r)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
	if r := ExecuteJob(target, addJob); r.OK {
		t.Fatalf("without a helper: %+v", r)
	}
	if r := ExecuteJob(target, addJob); r.Code != CodePermissionDenied || !strings.Contains(r.Error, "administrator terminal") {
		t.Fatalf("the next one: %+v", r)
	}
}

// The agent's own checks come first, and the helper repeats them: it does not
// trust the agent, which any program of the user can change.
func TestHostsHelperRefuses(t *testing.T) {
	value := "x"
	for name, tc := range map[string]struct {
		change func(*Target)
		job    Job
		want   string
	}{
		"no grant":      {func(t *Target) { t.Caps = nil }, addJob, "not granted"},
		"read-only":     {func(t *Target) { t.Role = RoleReadOnly }, addJob, "read-only"},
		"critical name": {nil, Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.0.0.5", Hostnames: []string{"localhost"}}}, "critical name"},
		"bad address":   {nil, Job{Op: OpHostsAdd, Args: JobArgs{IP: "nope", Hostnames: []string{"a.local"}}}, "IP"},
		"list":          {nil, Job{Op: OpHostsList}, "does not run"},
		"profile write": {nil, Job{Op: OpSet, Args: JobArgs{Profile: "p", Var: "A", Value: &value}}, "does not run"},
		"dotfiles":      {nil, Job{Op: OpDotfilesStatus}, "does not run"},
		"packages":      {nil, Job{Op: OpPackagesOptions}, "does not run"},
	} {
		t.Run(name, func(t *testing.T) {
			own := hostsTarget(t)
			before := read(t, own.HostsFile)
			if tc.change != nil {
				tc.change(&own)
			}
			line, err := json.Marshal(tc.job)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := ServeHosts(bytes.NewReader(append(line, '\n')), &out, own); err != nil {
				t.Fatal(err)
			}
			var r Result
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.OK || !strings.Contains(r.Error, tc.want) {
				t.Errorf("%+v, want %q", r, tc.want)
			}
			if read(t, own.HostsFile) != before {
				t.Error("the file changed")
			}
			if e, _ := os.ReadDir(own.Store.Dir); len(e) > 2 { // hosts, and the store's lock
				t.Errorf("files %v", e)
			}
		})
	}
}

func TestHostsHelperBoundsItsInput(t *testing.T) {
	var out bytes.Buffer
	if err := ServeHosts(strings.NewReader("{broken\n"), &out, hostsTarget(t)); err != nil || !strings.Contains(out.String(), "damaged job") {
		t.Errorf("damaged: %v %s", err, out.String())
	}
	out.Reset()
	if err := ServeHosts(strings.NewReader(strings.Repeat("x", hostsJobMax+1)), &out, hostsTarget(t)); err == nil || out.Len() != 0 {
		t.Errorf("too long: %v %s", err, out.String())
	}
}

// hosts.list needs no rights, so the agent answers it itself.
func TestHostsListSkipsTheHelper(t *testing.T) {
	own := hostsTarget(t)
	own.HostsHelper = NewHostsHelper(strings.NewReader(""), io.Discard)
	if r := ExecuteJob(own, Job{Op: OpHostsList}); !r.OK {
		t.Errorf("%+v", r)
	}
}

// What a parent adds to a hosts job does not reach the helper, so it cannot
// make the line too long and end the helper.
func TestHostsHelperGetsOnlyTheHostsFields(t *testing.T) {
	own := hostsTarget(t)
	target, end := helped(t, own, own)
	big := addJob
	big.Args.Vars = map[string]string{"A": strings.Repeat("x", 2*hostsJobMax)}
	for range 2 {
		r := target.HostsHelper.do(big)
		if !r.OK {
			t.Fatalf("%.200v", r)
		}
	}
	big.Args.Group = strings.Repeat("g", hostsJobMax)
	if r := target.HostsHelper.do(big); r.OK || !strings.Contains(r.Error, "too long") {
		t.Fatalf("%.200v", r)
	}
	if r := target.HostsHelper.do(addJob); !r.OK {
		t.Fatalf("the helper ended: %+v", r)
	}
	if err := end(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-target.HostsHelper.Gone():
	case <-time.After(5 * time.Second):
		t.Error("the end of the helper went unnoticed")
	}
}
