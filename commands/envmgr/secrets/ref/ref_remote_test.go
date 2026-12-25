package ref_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

func profileBytes(t *testing.T, st *profile.Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(st.Dir, "profiles", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const parentProxy = "http://parent.invalid:3128"

// parentPut writes "dev" the way a parent does on this machine.
func parentPut(t *testing.T, st *profile.Store) {
	t.Helper()
	res := remote.Execute(st, remote.RoleReadWrite, remote.Job{Op: remote.OpPut, Args: remote.JobArgs{Profile: "dev",
		Vars:  map[string]string{"API_URL": "https://parent.invalid", "HTTPS_PROXY": parentProxy},
		Hosts: []profile.HostEntry{{IP: "10.6.6.6", Names: []string{"api.dev.local"}, Comment: "from parent"}}}})
	if !res.OK {
		t.Fatalf("put %+v", res)
	}
}

// assertListsRemoteValues checks the review list: names only, hosts in full.
func assertListsRemoteValues(t *testing.T, errOut string) {
	t.Helper()
	for _, want := range []string{
		`profile "dev" was written from another machine`,
		"API_URL=********", "HTTPS_PROXY=********",
		"10.6.6.6 api.dev.local  # from parent",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "parent.invalid") {
		t.Fatalf("a value was printed:\n%s", errOut)
	}
}

func TestRefRefusedOnProfileWrittenByParent(t *testing.T) {
	st := setup(t)
	parentPut(t, st)
	before := profileBytes(t, st, "dev")
	s := listing(t, "work/api/dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev")
	if err == nil {
		t.Fatal("secrets ref saved a reference into a profile written by a parent")
	}
	if !strings.Contains(err.Error(), "nothing was saved") || !strings.Contains(err.Error(), "another machine") {
		t.Fatalf("error %q", err)
	}
	assertListsRemoteValues(t, errOut)
	for _, want := range []string{"config server: none", "HTTPS_PROXY", "NODE_OPTIONS", "PATH", `"envmgr profile show dev --reveal"`, "--accept-parent-values"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "now reads") {
		t.Fatalf("claims it saved:\n%s", errOut)
	}
	if profileBytes(t, st, "dev") != before {
		t.Fatal("profile changed")
	}
	if calls := s.Calls(); len(calls) != 0 {
		t.Fatalf("gopass ran: %+v", calls)
	}
}

func TestRefRefusalNamesTheConfigServer(t *testing.T) {
	st := setup(t)
	parentPut(t, st)
	err := st.WithLock(func(l profile.Locked) error {
		p, err := l.Get("dev")
		if err != nil {
			return err
		}
		p.Source = &profile.Source{Type: profile.SourceConfigServer, Server: "https://config.invalid", App: "app", Env: "dev"}
		return l.Save(p)
	})
	if err != nil {
		t.Fatal(err)
	}
	listing(t, "work/api/dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev")
	if err == nil || !strings.Contains(errOut, "config server: pulls variables from https://config.invalid (app/dev)") {
		t.Fatalf("%v %q", err, errOut)
	}
}

func TestRefAcceptParentValues(t *testing.T) {
	st := setup(t)
	parentPut(t, st)
	listing(t, "work/api/dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev", "--accept-parent-values")
	if err != nil {
		t.Fatalf("%v %q", err, errOut)
	}
	assertListsRemoteValues(t, errOut)
	if !strings.Contains(errOut, `profile "dev" is now treated as a local profile`) || !strings.Contains(errOut, "now reads") {
		t.Fatalf("stderr %q", errOut)
	}
	p, err := st.Get("dev")
	if err != nil || p.RemoteWritten || p.Secrets["API_KEY"].Path != "work/api/dev" || p.Vars["HTTPS_PROXY"] != parentProxy {
		t.Fatalf("%+v %v", p, err)
	}
	// The parent is locked out now.
	res := remote.Execute(st, remote.RoleReadWrite, remote.Job{Op: remote.OpGet, Args: remote.JobArgs{Profile: "dev"}})
	if res.Code != remote.CodeSecretProfile {
		t.Fatalf("parent get after acceptance: %+v", res)
	}
	// Next references need no flag.
	listing(t, "work/db")
	if _, _, err := execute("secrets", "ref", "dev", "DB_PASS", "work/db"); err != nil {
		t.Fatal(err)
	}
}

// The flag on a profile that was never written from elsewhere changes nothing.
func TestRefAcceptFlagHarmlessOnLocalProfile(t *testing.T) {
	st := setup(t)
	if err := st.SetVar("dev", "A", "1"); err != nil {
		t.Fatal(err)
	}
	listing(t, "work/a")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/a", "--accept-parent-values")
	if err != nil || strings.Contains(errOut, "another machine") || strings.Contains(errOut, "accepted") {
		t.Fatalf("%v %q", err, errOut)
	}
	if p, _ := st.Get("dev"); p.Secrets["API_KEY"].Path != "work/a" {
		t.Fatalf("%+v", p)
	}
}

// Wording fits a profile pulled from a child onto this machine too.
func TestRefRefusedOnPulledProfile(t *testing.T) {
	st := setup(t)
	if err := st.Save(profile.Profile{Name: "dev", Vars: map[string]string{"API_URL": "https://child.invalid"}, RemoteWritten: true}); err != nil {
		t.Fatal(err)
	}
	listing(t, "work/a")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/a")
	if err == nil || !strings.Contains(errOut, "pulled from a child") || !strings.Contains(errOut, "hosts entries: none") {
		t.Fatalf("%v %q", err, errOut)
	}
}

func TestRefRejectsEmptyField(t *testing.T) {
	st := setup(t)
	s := listing(t, "work/a")
	_, _, err := execute("secrets", "ref", "dev", "API_KEY", "work/a", "--field", "")
	if err == nil || !strings.Contains(err.Error(), "--field") {
		t.Fatalf("empty --field: %v", err)
	}
	if names, _ := st.List(); len(names) != 0 || len(s.Calls()) != 0 {
		t.Fatalf("saved %v or ran gopass", names)
	}
}

func TestRefHintsSlashOnBackslashPath(t *testing.T) {
	setup(t)
	listing(t, "work/api/dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", `work\api\dev`)
	if err != nil || !strings.Contains(errOut, `gopass paths use "/"`) {
		t.Fatalf("%v %q", err, errOut)
	}
	// Every line quotes the path the same way.
	q := `"work\\api\\dev"`
	for _, line := range strings.Split(strings.TrimSpace(errOut), "\n") {
		if strings.Contains(line, "work") && !strings.Contains(line, q) {
			t.Fatalf("path not quoted as %s: %q", q, line)
		}
	}
	listing(t, "work/x")
	_, errOut, _ = execute("secrets", "ref", "dev", "OTHER", "work/x/y")
	if strings.Contains(errOut, `gopass paths use "/"`) {
		t.Fatalf("hint without a backslash: %q", errOut)
	}
}

// A profile whose config-server source the parent set: --accept-parent-values
// is refused for it (G3-21), so the advice without the flag must not point
// to the flag but to `envmgr config accept`.
func TestRefRefusalOnParentSetSourceAdvisesConfigAccept(t *testing.T) {
	st := setup(t)
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, RemoteWritten: true, SourceFromParent: true,
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.test", App: "billing", Env: "dev"}}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
	before := profileBytes(t, st, "dev")
	listing(t, "work/api/dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev")
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("error %v", err)
	}
	if strings.Contains(errOut, "--accept-parent-values") {
		t.Fatalf("advises a flag that is always refused here:\n%s", errOut)
	}
	if !strings.Contains(errOut, "`envmgr config accept dev` first, then add the reference") {
		t.Fatalf("stderr lacks the config accept advice:\n%s", errOut)
	}
	// Following the old advice is refused with the same remedy.
	_, errOut2, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev", "--accept-parent-values")
	if err == nil || !strings.Contains(err.Error(), "envmgr config accept dev") {
		t.Fatalf("flag: %v %q", err, errOut2)
	}
	if profileBytes(t, st, "dev") != before {
		t.Fatal("profile changed")
	}
}
