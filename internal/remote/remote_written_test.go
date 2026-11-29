package remote

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// parentWrites are the parent mutations that leave values chosen by the
// parent in a profile ("dev" exists locally beforehand for unset).
var parentWrites = map[string]Job{
	"put":         {Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{"API_URL": "https://parent.invalid", "HTTPS_PROXY": "http://parent.invalid:3128"}, Hosts: []profile.HostEntry{{IP: "10.6.6.6", Names: []string{"api.dev.local"}}}}},
	"put creates": {Op: OpPut, Args: JobArgs{Profile: "fresh", Vars: map[string]string{"NODE_OPTIONS": "--require /tmp/x.js"}}},
	"set":         {Op: OpSet, Args: JobArgs{Profile: "dev", Var: "HTTPS_PROXY", Value: ptr("http://parent.invalid:3128")}},
	"set creates": {Op: OpSet, Args: JobArgs{Profile: "fresh", Var: "API_URL", Value: ptr("https://parent.invalid")}},
	"unset":       {Op: OpUnset, Args: JobArgs{Profile: "dev", Var: "NO_PROXY"}},
}

// The attack order: a parent writes a profile first, the user adds a
// reference to it later. The store refuses the reference.
func TestLocalReferenceRefusedAfterParentWrite(t *testing.T) {
	for label, j := range parentWrites {
		t.Run(label, func(t *testing.T) {
			st := &profile.Store{Dir: t.TempDir()}
			if err := st.SetVar("dev", "NO_PROXY", "localhost"); err != nil {
				t.Fatal(err)
			}
			if res := Execute(st, RoleReadWrite, j); !res.OK {
				t.Fatalf("parent write: %+v", res)
			}
			if p, err := st.Get(j.Args.Profile); err != nil || !p.RemoteWritten {
				t.Fatalf("not marked: %+v %v", p, err)
			}
			before := profileFile(t, st, j.Args.Profile)
			if err := st.SetSecret(j.Args.Profile, "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
				t.Fatalf("a reference was added to a profile written by the parent: %v", err)
			}
			err := st.WithLock(func(l profile.Locked) error { return l.SetSecret(j.Args.Profile, "API_KEY", testRef) })
			if !errors.Is(err, profile.ErrRemoteWritten) {
				t.Fatalf("Locked.SetSecret added a reference to a profile written by the parent: %v", err)
			}
			if profileFile(t, st, j.Args.Profile) != before {
				t.Fatal("profile changed by a refused SetSecret")
			}
		})
	}
}

// Local edits after a parent write keep the mark.
func TestLocalEditsAfterParentWriteKeepRefusal(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	if res := Execute(st, RoleReadWrite, parentWrites["put"]); !res.OK {
		t.Fatal(res.Error)
	}
	for _, edit := range []func() error{
		func() error { return st.SetVar("dev", "API_URL", "https://mine.invalid") },
		func() error { return st.UnsetVar("dev", "HTTPS_PROXY") },
		func() error { return st.UnsetHost("dev", "api.dev.local") },
		func() error { return st.SetHost("dev", "10.0.0.1", "mine.local") },
	} {
		if err := edit(); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSecret("dev", "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
			t.Fatalf("refusal lost after a local edit: %v", err)
		}
	}
}

// A parent keeps managing a marked profile without references, and the mark
// does not travel in a get answer.
func TestParentStillManagesMarkedProfile(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	for _, j := range []Job{
		parentWrites["put"],
		{Op: OpGet, Args: JobArgs{Profile: "dev"}},
		{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "B", Value: ptr("2")}},
		{Op: OpUnset, Args: JobArgs{Profile: "dev", Var: "B"}},
		parentWrites["put"],
	} {
		res := Execute(st, RoleReadWrite, j)
		if !res.OK {
			t.Fatalf("%s: %+v", j.Op, res)
		}
		if res.Profile != nil && res.Profile.RemoteWritten {
			t.Fatalf("get answer carries the mark: %+v", res.Profile)
		}
	}
	if res := Execute(st, RoleReadWrite, Job{Op: OpDelete, Args: JobArgs{Profile: "dev"}}); !res.OK {
		t.Fatalf("delete %+v", res)
	}
	// Deleting removes the mark with the file.
	if err := st.SetSecret("dev", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
}

// After an accepted reference the profile is local, and the parent is
// refused on it because it has references.
func TestAcceptedReferenceBlocksTheParent(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	if res := Execute(st, RoleReadWrite, parentWrites["put"]); !res.OK {
		t.Fatal(res.Error)
	}
	if err := st.SetSecretAccepted("dev", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
	target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: tempHosts(t)}
	for _, j := range opsOnProfile("dev") {
		if res := ExecuteJob(target, j); res.Code != CodeSecretProfile {
			t.Fatalf("%s after acceptance: %+v", j.Op, res)
		}
	}
}

// markJobs try to clear or choose the mark through the real child decode
// path. Each must leave "dev" marked.
var markJobs = []string{
	`{"id":"%ID%","op":"put","args":{"profile":"dev","vars":{"A":"1"},"remoteWritten":false}}`,
	`{"id":"%ID%","op":"put","remoteWritten":false,"args":{"profile":"dev","vars":{"A":"1"}}}`,
	`{"id":"%ID%","op":"set","args":{"profile":"dev","var":"B","value":"2","remoteWritten":false}}`,
	`{"id":"%ID%","op":"unset","args":{"profile":"dev","var":"B","remoteWritten":false}}`,
	`{"id":"%ID%","op":"put","args":{"profile":"dev","vars":{"A":"1"}},"profile":{"name":"dev","remoteWritten":false}}`,
}

func TestJobCannotClearTheMark(t *testing.T) {
	fp := newFakeParent(t, markJobs)
	st := &profile.Store{Dir: t.TempDir()}
	a, err := NewAgent(fp.binding(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.HostsFile = tempHosts(t)
	for i := range markJobs {
		if err := a.once(context.Background()); err != nil {
			t.Fatal(err)
		}
		p, err := st.Get("dev")
		if err != nil || !p.RemoteWritten {
			t.Fatalf("job %d left dev unmarked: %+v %v", i, p, err)
		}
		if !strings.Contains(profileFile(t, st, "dev"), `"remoteWritten": true`) {
			t.Fatalf("job %d: mark not on disk", i)
		}
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	for i, res := range fp.results[:4] {
		if !res.OK {
			t.Fatalf("job %d: %+v", i, res)
		}
	}
	if err := st.SetSecret("dev", "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
		t.Fatalf("SetSecret after remote jobs: %v", err)
	}
}

// The hub decodes a child's answer strictly: one that carries the mark is
// still accepted (and CheckChildProfile takes it), whatever its value.
func TestHubAcceptsAnswerWithMark(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	hostileChild(t, e, c, func(Job) Result {
		return Result{OK: true, Profile: &profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, RemoteWritten: true}}
	})
	res := relayOK(t, e, "kid", Job{Op: OpGet, Args: JobArgs{Profile: "dev"}})
	if res.Profile == nil || res.Profile.Vars["A"] != "1" {
		t.Fatalf("%+v", res)
	}
	if err := CheckChildProfile(*res.Profile); err != nil {
		t.Fatal(err)
	}
}

// A real child marks what its parent writes through the hub, and the parent
// still reads it.
func TestRealChildMarksParentWrites(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	c.run(t, e)
	relayOK(t, e, "kid", parentWrites["set creates"])
	res := relayOK(t, e, "kid", Job{Op: OpGet, Args: JobArgs{Profile: "fresh"}})
	if res.Profile == nil || res.Profile.Vars["API_URL"] != "https://parent.invalid" {
		t.Fatalf("get %+v", res)
	}
	if err := c.store.SetSecret("fresh", "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
		t.Fatalf("child accepted a reference in a parent-written profile: %v", err)
	}
}
