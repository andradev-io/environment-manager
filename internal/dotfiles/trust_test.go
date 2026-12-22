package dotfiles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Trust round (a dotfiles repository that is not fully trusted): the
// manifest gate, the sensitive destinations, the trust anchors and git's
// hardening. All in temp folders; links are made with copy mode so that the
// tests run on Windows without symlink rights.

func trustService(w world) Service {
	return Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
}

func setManifest(t *testing.T, w world, links string) {
	t.Helper()
	write(t, filepath.Join(w.repo, ManifestFile), `{"links": [`+links+`]}`)
}

func linkReviewed(t *testing.T, s Service, w world, c Consent) (LinkResult, string, error) {
	t.Helper()
	var out bytes.Buffer
	res, _, err := s.LinkReviewed(context.Background(), LinkOptions{Dir: w.repo, Copy: true}, c, &out)
	return res, out.String(), err
}

func approvalExists(w world) bool { return exists(filepath.Join(w.envmgr, "dotfiles-approved.json")) }

func TestGateSensitiveNeedsFlag(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": ".zshrc", "dest": "~/.zshrc"}`)

	// --yes alone, and a person saying yes, are not enough
	for name, c := range map[string]Consent{
		"yes":    {Yes: true},
		"person": {Confirm: func(Review) (bool, error) { t.Fatal("asked before the sensitive check"); return true, nil }},
	} {
		_, out, err := linkReviewed(t, s, w, c)
		if !errors.Is(err, ErrSensitiveNotAllowed) {
			t.Fatalf("%s: err = %v", name, err)
		}
		if !strings.Contains(out, "+ ~/.zshrc") || !strings.Contains(out, "[sensitive]") || !strings.Contains(out, "not approved yet") {
			t.Errorf("%s: review:\n%s", name, out)
		}
		if exists(filepath.Join(w.home, ".zshrc")) || approvalExists(w) {
			t.Fatalf("%s: linked or approved without --allow-sensitive", name)
		}
	}
	// --allow-sensitive without --yes and without a terminal: still refused
	if _, _, err := linkReviewed(t, s, w, Consent{AllowSensitive: true}); !errors.Is(err, ErrApprovalNeeded) {
		t.Fatalf("allow-sensitive alone: %v", err)
	}
	// --allow-sensitive and a person's yes
	asked := false
	res, _, err := linkReviewed(t, s, w, Consent{AllowSensitive: true, Confirm: func(r Review) (bool, error) {
		asked = len(r.Sensitive()) == 1
		return true, nil
	}})
	if err != nil || res.Failed() != 0 || !asked {
		t.Fatalf("approved: %v %v asked=%v", err, res.Actions, asked)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".zshrc")); string(b) != "# zsh" {
		t.Fatalf("not linked: %q", b)
	}
	if !approvalExists(w) {
		t.Fatal("approval not saved")
	}
}

func TestGateUnchangedLinksSilently(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}, {"src": ".zshrc", "dest": "~/.zshrc"}`)
	if _, _, err := linkReviewed(t, s, w, Consent{Yes: true, AllowSensitive: true}); err != nil {
		t.Fatal(err)
	}
	// the same links in another order, the user's copy deleted: no question
	setManifest(t, w, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "./keys", "dest": "~/.config/app/keys"}`)
	if err := os.Remove(filepath.Join(w.home, ".config", "app", "keys")); err != nil {
		t.Fatal(err)
	}
	res, out, err := linkReviewed(t, s, w, Consent{Confirm: func(Review) (bool, error) { t.Fatal("asked"); return false, nil }})
	if err != nil || res.Failed() != 0 || out != "" {
		t.Fatalf("unchanged: %v %v\n%s", err, res.Actions, out)
	}
	if !exists(filepath.Join(w.home, ".config", "app", "keys")) {
		t.Fatal("not linked again")
	}
}

func TestGateChangedNonInteractiveLinksNothing(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}`)
	if _, _, err := linkReviewed(t, s, w, Consent{Yes: true}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(w.envmgr, "dotfiles-approved.json"))
	if err != nil {
		t.Fatal(err)
	}
	setManifest(t, w, `{"src": "sel", "dest": "~/.config/app/keys"}, {"src": "prof", "dest": "~/.config/other/prof"}`)
	res, out, err := linkReviewed(t, s, w, Consent{})
	if !errors.Is(err, ErrApprovalNeeded) || len(res.Actions) != 0 {
		t.Fatalf("err = %v, actions %v", err, res.Actions)
	}
	for _, want := range []string{"changed since you approved", "~ ~/.config/app/keys", "(was <- keys)", "+ ~/.config/other/prof"} {
		if !strings.Contains(out, want) {
			t.Errorf("review lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "evil") || strings.Contains(out, "PATH") {
		t.Errorf("the review shows file contents:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, ".config", "app", "keys")); string(b) != "evil key" {
		t.Errorf("the approved copy changed: %q", b)
	}
	if exists(filepath.Join(w.home, ".config", "other")) {
		t.Error("a new entry was linked")
	}
	if after, _ := os.ReadFile(filepath.Join(w.envmgr, "dotfiles-approved.json")); !bytes.Equal(before, after) {
		t.Error("the approval changed")
	}
	// the person says no: the same
	if _, _, err := linkReviewed(t, s, w, Consent{Confirm: func(Review) (bool, error) { return false, nil }}); !errors.Is(err, ErrDeclined) {
		t.Fatalf("declined: %v", err)
	}
	if exists(filepath.Join(w.home, ".config", "other")) {
		t.Error("linked after a no")
	}
	// removed entries are listed too
	setManifest(t, w, `{"src": "prof", "dest": "~/.config/other/prof"}`)
	_, out, _ = linkReviewed(t, s, w, Consent{})
	if !strings.Contains(out, "- ~/.config/app/keys <- keys (no longer in the manifest") {
		t.Errorf("removed entry not shown:\n%s", out)
	}
}

func TestGateApprovalSavedOnlyAfterSuccess(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}`)
	rev, err := s.Review(w.repo)
	if err != nil || !rev.First || len(rev.Changes) != 1 {
		t.Fatalf("review %+v %v", rev.Changes, err)
	}
	// the manifest changed between the review and the link
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}, {"src": "sel", "dest": "~/.config/app/sel"}`)
	if _, err := s.Link(context.Background(), LinkOptions{Dir: w.repo, Copy: true, ExpectHash: rev.Hash, Approve: true}); !errors.Is(err, ErrManifestChanged) {
		t.Fatalf("stale review: %v", err)
	}
	if approvalExists(w) || exists(filepath.Join(w.home, ".config", "app")) {
		t.Fatal("linked or approved after the manifest changed")
	}
	// a cancelled run approves nothing
	if _, err := s.Link(cancelled(), LinkOptions{Dir: w.repo, Copy: true, Approve: true}); err == nil || approvalExists(w) {
		t.Fatalf("cancelled: %v, approval saved %v", err, approvalExists(w))
	}
	// a failed entry is not approved; the others are
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}, {"src": "gone", "dest": "~/.config/app/gone"}`)
	res, _, err := linkReviewed(t, s, w, Consent{Yes: true})
	if err != nil || res.Failed() != 1 {
		t.Fatalf("%v %v", err, res.Actions)
	}
	rev, err = s.Review(w.repo)
	if err != nil || len(rev.Changes) != 1 || rev.Changes[0].Link.Src != "gone" {
		t.Fatalf("after a failed entry: %+v %v", rev.Changes, err)
	}
	// a dry run approves nothing either
	if err := os.Remove(filepath.Join(w.envmgr, "dotfiles-approved.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Link(context.Background(), LinkOptions{Dir: w.repo, DryRun: true, Approve: true}); err != nil || approvalExists(w) {
		t.Fatalf("dry run: %v", err)
	}
}

// State of an older envmgr: no approval record, entries it linked count as
// approved; only new ones are reviewed.
func TestGateMigratesLinkedEntries(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	if _, err := s.Link(context.Background(), LinkOptions{Dir: w.repo, Copy: true}); err != nil {
		t.Fatal(err)
	}
	if approvalExists(w) {
		t.Fatal("a plain Link approved")
	}
	rev, err := s.Review(w.repo)
	if err != nil || len(rev.Changes) != 0 {
		t.Fatalf("linked entry not counted as approved: %+v %v", rev.Changes, err)
	}
	setManifest(t, w, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "keys", "dest": "~/.config/app/keys"}`)
	if rev, _ = s.Review(w.repo); len(rev.Changes) != 1 || rev.First || rev.Changes[0].Kind != ChangeAdded {
		t.Fatalf("new entry: %+v first=%v", rev.Changes, rev.First)
	}
}

func TestApprovalReadStrictly(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": "keys", "dest": "~/.config/app/keys"}`)
	if err := s.Store.SaveApproval(Approval{Repo: w.repo, Links: []ApprovedLink{{Dest: "~/.x", Src: "x"}}}); err != nil {
		t.Fatal(err)
	}
	if a, ok, err := s.Store.LoadApproval(); err != nil || !ok || len(a.Links) != 1 {
		t.Fatalf("round trip: %+v %v %v", a, ok, err)
	}
	p := filepath.Join(w.envmgr, "dotfiles-approved.json")
	b, _ := os.ReadFile(p)
	for name, bad := range map[string]string{
		"unknown field": strings.Replace(string(b), `"repo"`, `"extra": 1, "repo"`, 1),
		"hash":          strings.Replace(string(b), `"~/.x"`, `"~/.y"`, 1),
		"version":       strings.Replace(string(b), `"version": 1`, `"version": 2`, 1),
		"trailing":      string(b) + "{}",
	} {
		write(t, p, bad)
		if _, _, err := s.Store.LoadApproval(); !errors.Is(err, ErrApprovalDamaged) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := s.Review(w.repo); !errors.Is(err, ErrApprovalDamaged) {
			t.Errorf("%s: review went on: %v", name, err)
		}
	}
}

func TestSensitiveDestinations(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	env := func(k string) string { return "" }
	roots := sensitiveRoots(home, "", runtime.GOOS, env)
	for _, rel := range []string{
		".zshenv", ".zshrc", ".zprofile", ".bashrc", ".bash_profile", ".profile",
		".ssh/config", ".ssh/authorized_keys", ".ssh/rc", ".ssh/environment", ".ssh",
		".gitconfig", ".config/git/config", ".gnupg/gpg.conf", ".config/gopass", ".password-store",
		"Documents/PowerShell/Microsoft.PowerShell_profile.ps1", "Documents/WindowsPowerShell",
		"OneDrive/Documents/PowerShell/Microsoft.PowerShell_profile.ps1",
		".config/fish/config.fish", ".npmrc", ".pypirc", ".netrc", ".docker/config.json", ".kube/config",
		".aws/credentials", ".config/gh/hosts.yml",
		".config", // holds .config/git/config and others
	} {
		if !isSensitive(filepath.Join(home, filepath.FromSlash(rel)), roots) {
			t.Errorf("%s is not sensitive", rel)
		}
	}
	for _, rel := range []string{".config/nvim", ".tmux.conf", ".config/git/ignore", ".sshx", ".vimrc", ".docker/other.json"} {
		if isSensitive(filepath.Join(home, filepath.FromSlash(rel)), roots) {
			t.Errorf("%s is sensitive", rel)
		}
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		if !isSensitive(filepath.Join(home, ".SSH", "Config"), roots) || !isSensitive(filepath.Join(home, ".ZSHRC"), roots) {
			t.Error("case differences hide a sensitive destination")
		}
	}
	xdg := filepath.Join(t.TempDir(), "cfg")
	zd := filepath.Join(t.TempDir(), "zsh")
	roots = sensitiveRoots(home, "", runtime.GOOS, func(k string) string {
		return map[string]string{"XDG_CONFIG_HOME": xdg, "ZDOTDIR": zd}[k]
	})
	for _, p := range []string{filepath.Join(xdg, "git", "config"), filepath.Join(xdg, "fish", "config.fish"), filepath.Join(zd, ".zshrc")} {
		if !isSensitive(p, roots) {
			t.Errorf("%s is not sensitive", p)
		}
	}
}

// An entry skipped for a missing command is judged by its destination: once
// the command is installed it would link without another review.
func TestSensitiveSkippedEntry(t *testing.T) {
	w := newWorld(t)
	s := trustService(w)
	setManifest(t, w, `{"src": ".zshrc", "dest": "~/.zshenv", "requires": ["envmgr-no-such-tool"]}, {"src": "keys", "dest": "~/.zshrc", "os": ["plan9"]}`)
	rev, err := s.Review(w.repo)
	if err != nil || len(rev.Changes) != 2 {
		t.Fatalf("%+v %v", rev.Changes, err)
	}
	for _, c := range rev.Changes {
		want := c.Link.Dest == "~/.zshenv" // the other is for another OS
		if c.Sensitive != want {
			t.Errorf("%s sensitive = %v", c.Link.Dest, c.Sensitive)
		}
	}
	if _, _, err := linkReviewed(t, s, w, Consent{Yes: true}); !errors.Is(err, ErrSensitiveNotAllowed) {
		t.Fatalf("skipped sensitive entry approved without the flag: %v", err)
	}
}

func TestGuardProtectsTrustAnchors(t *testing.T) {
	w := newWorld(t)
	write(t, filepath.Join(w.home, ".gnupg", "gpg.conf"), "keep")
	m := Manifest{Links: []Link{
		{Src: "keys", Dest: "~/.gnupg/gpg.conf"},
		{Src: "keys", Dest: "~/.password-store/x.gpg"},
		{Src: "keys", Dest: "~/.config/gopass/config"},
		{Src: "keys", Dest: "~/.config/app/ok"},
	}}
	items, err := w.plan(m, Applied{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		refused := it.State == StateRefused
		if want := it.Link.Dest != "~/.config/app/ok"; refused != want {
			t.Errorf("%s: %s %s", it.Link.Dest, it.State, it.Detail)
		}
	}
	// an anchor itself, and a folder that holds one
	items, err = w.plan(Manifest{Links: []Link{{Src: "keys", Dest: "~/.gnupg"}, {Src: "sel", Dest: "~/.config/gopass"}}}, Applied{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.State != StateRefused || !strings.Contains(it.Detail, "is ") {
			t.Errorf("%s: %s %s", it.Link.Dest, it.State, it.Detail)
		}
	}
	a := Applied{}
	w.link(t, m, &a, true)
	if b, _ := os.ReadFile(filepath.Join(w.home, ".gnupg", "gpg.conf")); string(b) != "keep" {
		t.Errorf("gpg.conf replaced: %q", b)
	}
	s := trustService(w)
	for _, d := range []string{filepath.Join(w.home, ".password-store"), filepath.Join(w.home, ".gnupg", "repo")} {
		if err := s.CheckRepoDir(d); err == nil || !strings.HasPrefix(err.Error(), "refused") {
			t.Errorf("clone into %s: %v", d, err)
		}
	}
}

func TestGitEnvironIsClean(t *testing.T) {
	for _, k := range []string{"GIT_SSH_COMMAND", "GIT_SSH", "GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL", "GIT_EXEC_PATH", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_DIR", "GIT_ALLOW_PROTOCOL"} {
		t.Setenv(k, "evil")
	}
	t.Setenv("GIT_CONFIG_KEY_0", "core.sshCommand")
	t.Setenv("GIT_CONFIG_VALUE_0", "evil")
	t.Setenv("LC_ALL", "C")
	for name, opt := range map[string]GitOptions{"parent": {}, "given": {Env: append(os.Environ(), "GIT_SSH_COMMAND=evil2")}} {
		env := gitEnviron(opt)
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			if strings.Contains(v, "evil") || strings.EqualFold(k, "SSH_ASKPASS") || (strings.HasPrefix(strings.ToUpper(k), "GIT_") && k != "GIT_LFS_SKIP_SMUDGE" && k != "GIT_ALLOW_PROTOCOL") {
				t.Errorf("%s: %s reaches git", name, kv)
			}
		}
		if lookupEnv(env, "PATH") == "" || lookupEnv(env, "LC_ALL") != "C" {
			t.Errorf("%s: PATH or LC_ALL dropped", name)
		}
		if lookupEnv(env, "GIT_LFS_SKIP_SMUDGE") != "1" || lookupEnv(env, "GIT_ALLOW_PROTOCOL") != gitAllowedProtocols {
			t.Errorf("%s: hardening variables missing", name)
		}
	}
}

// The repository's own hooks never run when envmgr pulls: a post-merge hook
// that would write a marker file leaves none.
func TestPullRunsNoHooks(t *testing.T) {
	w := newWorld(t)
	env := gitEnv(t, "")
	origin := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	gitIn := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-C", dir}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	addHook := func(repo, marker string) {
		t.Helper()
		p := filepath.Join(repo, ".git", "hooks", "post-merge")
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho ran > '"+filepath.ToSlash(marker)+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ours, control := filepath.Join(w.root, "ours"), filepath.Join(w.root, "control")
	for _, d := range []string{ours, control} {
		if err := Clone(context.Background(), origin, d, &bytes.Buffer{}, GitOptions{Env: env, NoPrompt: true}); err != nil {
			t.Fatal(err)
		}
	}
	marker, controlMarker := filepath.Join(w.root, "hook-ran"), filepath.Join(w.root, "control-hook-ran")
	addHook(ours, marker)
	addHook(control, controlMarker)
	write(t, filepath.Join(origin, "new"), "x")
	gitIn(origin, "add", "-A")
	gitIn(origin, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "y")

	// a plain git pull runs the hook here (else the test proves nothing)
	gitIn(control, "pull", "--ff-only")
	if !exists(controlMarker) {
		t.Skip("git does not run hooks here; nothing to compare with")
	}
	if err := Pull(context.Background(), ours, &bytes.Buffer{}, GitOptions{Env: env, NoPrompt: true}); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(ours, "new")) {
		t.Fatal("the pull did not fast-forward")
	}
	if exists(marker) {
		t.Fatal("the repository's post-merge hook ran")
	}
}
