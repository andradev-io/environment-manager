package install

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
)

const repoPackages = "version: 1\ngroups:\n  base:\n    - jq\n    - ripgrep\n  dev:\n    - git\n"

// repoWorld registers a dotfiles repository holding the package file.
func repoWorld(t *testing.T) (*world, string) {
	w := debianWorld(t)
	w.m.noPassword = true
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: w.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(repo, ".envmgr.packages.yaml")
	if err := os.WriteFile(f, []byte(repoPackages), 0o600); err != nil {
		t.Fatal(err)
	}
	return w, f
}

func repoReq(f string, groups ...string) packages.Request {
	return packages.Request{File: f, Groups: groups, Policy: pkgfile.Private, Origin: pkgfile.Origin{Kind: pkgfile.OriginPath}}
}

// approve runs a reviewed (attended) run and records the approval.
func approve(t *testing.T, w *world, req packages.Request) {
	t.Helper()
	p := w.prepare(req, Options{})
	if !p.Plan().RepoFile {
		t.Fatal("not a repository file")
	}
	if err := p.RecordApproval(); err != nil {
		t.Fatal(err)
	}
	p.Close()
}

func installedNames(rep Report) []string {
	var out []string
	for _, it := range rep.Items {
		if it.Outcome == Installed {
			out = append(out, it.Name)
		}
	}
	return out
}

func TestApprovals(t *testing.T) {
	t.Run("no record: nothing unattended, exit 3", func(t *testing.T) {
		w, f := repoWorld(t)
		p := w.prepare(repoReq(f, "base"), Options{Unattended: true})
		rep := w.run(p)
		if len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
			t.Errorf("ran %q exit %d", attached(w.m), rep.ExitCode())
		}
		if it := itemOf(t, rep.Items, "jq"); !strings.Contains(it.Reason, "review it once: envmgr packages install --file") || !strings.Contains(it.Reason, "--group base") {
			t.Errorf("%+v", it)
		}
	})
	t.Run("a confirmed run approves; then --yes runs", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		fi, err := os.Stat(filepath.Join(w.home, ApprovalsFile))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", fi.Mode())
		}
		rep := w.run(w.prepare(repoReq(f, "base"), Options{Unattended: true}))
		if got := installedNames(rep); strings.Join(got, ",") != "jq,ripgrep" {
			t.Errorf("installed %q, items %+v", got, rep.Items)
		}
	})
	t.Run("no at the confirmation records nothing", func(t *testing.T) {
		w, f := repoWorld(t)
		p := w.prepare(repoReq(f, "base"), Options{})
		p.Close() // "no": RecordApproval is not called
		if _, err := os.Stat(filepath.Join(w.home, ApprovalsFile)); err == nil {
			t.Error("written")
		}
	})
	t.Run("same hash, a new group: only the approved entries run", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		rep := w.run(w.prepare(repoReq(f, "base", "dev"), Options{Unattended: true}))
		if got := installedNames(rep); strings.Join(got, ",") != "jq,ripgrep" {
			t.Errorf("installed %q", got)
		}
		if it := itemOf(t, rep.Items, "git"); it.Outcome != NeedsPerson {
			t.Errorf("git %+v", it)
		}
		approve(t, w, repoReq(f, "dev")) // adds to the record
		w.m.installed = map[string]bool{}
		rep = w.run(w.prepare(repoReq(f, "base", "dev"), Options{Unattended: true}))
		if got := installedNames(rep); len(got) != 3 {
			t.Errorf("installed %q", got)
		}
	})
	t.Run("one blank line changed asks again", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		if err := os.WriteFile(f, []byte(repoPackages+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep := w.run(w.prepare(repoReq(f, "base"), Options{Unattended: true}))
		if len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
			t.Errorf("ran %q", attached(w.m))
		}
	})
	t.Run("dotfiles pull adds to a remembered group: asks again", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		if err := os.WriteFile(f, []byte(strings.Replace(repoPackages, "    - ripgrep\n", "    - ripgrep\n    - bat\n", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		w.run(w.prepare(repoReq(f, "base"), Options{Unattended: true}))
		if len(w.m.attachs) != 0 {
			t.Errorf("ran %q", attached(w.m))
		}
	})
	t.Run("a CRLF checkout is still approved", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		if err := os.WriteFile(f, []byte(string(rune(0xFEFF))+strings.ReplaceAll(repoPackages, "\n", "\r\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		rep := w.run(w.prepare(repoReq(f, "base"), Options{Unattended: true}))
		if len(installedNames(rep)) != 2 {
			t.Errorf("items %+v", rep.Items)
		}
	})
	t.Run("a corrupt record: no approvals, a warning", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		path := filepath.Join(w.home, ApprovalsFile)
		data, _ := os.ReadFile(path)
		if err := os.WriteFile(path, []byte(strings.Replace(string(data), `"version": 1`, `"version": 1, "extra": true`, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		p := w.prepare(repoReq(f, "base"), Options{Unattended: true})
		if len(p.Steps()) != 0 || !strings.Contains(strings.Join(p.Warnings(), "\n"), "not valid") {
			t.Errorf("steps %q warnings %q", argvs(p), p.Warnings())
		}
	})
	t.Run("ENVMGR_HOME inside the repository: no approvals", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		// Move the home into the repository, keeping its files.
		repo := filepath.Dir(f)
		inside := filepath.Join(repo, "home")
		if err := os.Rename(w.home, inside); err != nil {
			t.Skip("cannot move the home:", err)
		}
		w.home = inside
		w.svc.HomeDir = inside
		p := w.prepare(repoReq(f, "base"), Options{Unattended: true})
		if len(p.Steps()) != 0 || !strings.Contains(strings.Join(p.Warnings(), "\n"), "approvals are not used") {
			t.Errorf("steps %q warnings %q", argvs(p), p.Warnings())
		}
	})
	t.Run("--expect-plan with one unapproved entry runs nothing", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		id := w.prepare(repoReq(f, "base", "dev"), Options{PlanOnly: true}).ID()
		p := w.prepare(repoReq(f, "base", "dev"), Options{ExpectPlan: id})
		rep := w.run(p)
		if len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
			t.Errorf("ran %q exit %d", attached(w.m), rep.ExitCode())
		}
	})
	t.Run("a source registered in this run drives nothing, approved or not", func(t *testing.T) {
		w, f := repoWorld(t)
		approve(t, w, repoReq(f, "base"))
		w.m.queries = nil
		p := w.prepare(repoReq(f, "base"), Options{Unattended: true, NewSource: true})
		if len(p.Steps()) != 0 || len(w.m.queries) != 0 {
			t.Errorf("steps %q queries %d", argvs(p), len(w.m.queries))
		}
		if it := itemOf(t, p.Items(), "jq"); !strings.Contains(it.Reason, "registered in this run") {
			t.Errorf("%+v", it)
		}
	})
	t.Run("an unreviewed run records nothing", func(t *testing.T) {
		w, f := repoWorld(t)
		p := w.prepare(repoReq(f, "base"), Options{Unattended: true})
		if err := p.RecordApproval(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(w.home, ApprovalsFile)); err == nil {
			t.Error("written")
		}
	})
}

// An approval names the resolved entry: another id or elevation asks again.
func TestApprovalIdentity(t *testing.T) {
	home := t.TempDir()
	st := approvalStore{path: filepath.Join(home, ApprovalsFile), doc: approvalsDoc{Version: 1, Files: map[string]approvalRecord{}}}
	hash := strings.Repeat("ab", 32)
	file, otherFile := filepath.Join(home, "r", "p.yaml"), filepath.Join(home, "r", "other.yaml")
	k := approvalEntry{Name: "jq", Kind: "command", Manager: "apt", ID: "jq", Elevated: true}
	if err := st.record(file, hash, []approvalEntry{k}, fixedNow()); err != nil {
		t.Fatal(err)
	}
	data, err := readState(st.path)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseApprovals(data)
	if err != nil {
		t.Fatal(err)
	}
	st.doc = doc
	if !st.approved(file, hash, k) {
		t.Error("not approved")
	}
	for _, other := range []approvalEntry{
		{Name: "jq", Kind: "command", Manager: "apt", ID: "jq-other", Elevated: true},
		{Name: "jq", Kind: "command", Manager: "apt", ID: "jq", Elevated: false},
		{Name: "jq", Kind: "command", Manager: "brew", ID: "jq", Elevated: true},
		{Name: "jq", Kind: "release", Manager: "apt", ID: "jq", Elevated: true},
	} {
		if st.approved(file, hash, other) {
			t.Errorf("%+v approved", other)
		}
	}
	if st.approved(file, strings.Repeat("cd", 32), k) || st.approved(otherFile, hash, k) {
		t.Error("another hash or file approved")
	}
	// Another hash replaces the record.
	if err := st.record(file, strings.Repeat("cd", 32), nil, fixedNow()); err != nil {
		t.Fatal(err)
	}
	data, _ = readState(st.path)
	if strings.Contains(string(data), `"jq"`) {
		t.Errorf("the old entries survived a hash change: %s", data)
	}
}

// Strict reading.
func TestParseApprovalsStrict(t *testing.T) {
	jp, _ := json.Marshal(filepath.Join(t.TempDir(), "p.yaml"))
	path := string(jp)
	good := `{"version":1,"files":{` + path + `:{"sha256":"` + strings.Repeat("ab", 32) + `","approved":"2026-11-29T00:00:00Z","entries":[{"name":"jq","kind":"command","manager":"apt","bucket":"","id":"jq","elevated":true}]}}}`
	if _, err := parseApprovals([]byte(good)); err != nil {
		t.Fatalf("good: %v", err)
	}
	bad := map[string]string{
		"unknown key":    strings.Replace(good, `"version":1`, `"version":1,"x":1`, 1),
		"version 2":      strings.Replace(good, `"version":1`, `"version":2`, 1),
		"duplicate key":  strings.Replace(good, `"version":1`, `"version":1,"version":1`, 1),
		"trailing":       good + `{}`,
		"bad hash":       strings.Replace(good, strings.Repeat("ab", 32), "00", 1),
		"bad kind":       strings.Replace(good, `"kind":"command"`, `"kind":"release"`, 1),
		"bad id":         strings.Replace(good, `"id":"jq"`, `"id":"-jq"`, 1),
		"bad manager":    strings.Replace(good, `"manager":"apt"`, `"manager":"zypper"`, 1),
		"relative path":  strings.Replace(good, path, `"p.yaml"`, 1),
		"no files":       `{"version":1}`,
		"entry key":      strings.Replace(good, `"elevated":true`, `"elevated":true,"extra":1`, 1),
		"bucket on apt":  strings.Replace(good, `"bucket":""`, `"bucket":"main"`, 1),
		"not rfc 3339":   strings.Replace(good, "2026-11-29T00:00:00Z", "yesterday", 1),
		"control in key": strings.Replace(good, `p.yaml"`, `p\u001b.yaml"`, 1),
	}
	for name, doc := range bad {
		if _, err := parseApprovals([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func fixedNow() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }

func TestPrepareRefusesBadOptions(t *testing.T) {
	w := debianWorld(t)
	for name, o := range map[string]Options{
		"--yes --ask":           {Unattended: true, Ask: true},
		"bad id":                {ExpectPlan: "abc"},
		"--plan --expect-plan":  {PlanOnly: true, ExpectPlan: strings.Repeat("a", 64)},
		"unsafe retry command":  {RetryCommand: "envmgr \x1b[2J"},
		"upper-case id letters": {ExpectPlan: strings.Repeat("A", 64)},
	} {
		_, err := w.host.Prepare(context.Background(), w.svc, names("jq"), o)
		if !errors.Is(err, ErrOptions) || ErrorCode(err) != exitcode.Refused {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := w.host.Prepare(context.Background(), w.svc, packages.Request{Names: []string{"jq"}, Target: &packages.Target{}}, Options{})
	if ErrorCode(err) != exitcode.Refused {
		t.Errorf("target: %v", err)
	}
}
