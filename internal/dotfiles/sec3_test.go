package dotfiles

// Regression tests for the last security fix round (F3 NT and device
// spellings, F5/F1 junctions, F9 remote helpers in pull, cosmetic messages).
// Each failed on the code before its fix (ff7fc80). Everything runs in temp
// folders; network paths name 127.0.0.1 only and are blocked by fsGate before
// any lookup.

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// F3: a destination in the NT namespace (\??\UNC\..., /??/..., any case), as
// written or produced by $XDG_CONFIG_HOME or $APPDATA, and (Windows) one that
// names a device, is refused by name: nothing looks it up.
func TestNTAndDevicePathsRefusedBeforeLookup(t *testing.T) {
	nt := `\??\UNC\127.0.0.1\zzshare`
	dests := map[string]string{
		"slash NT": "/??/UNC/127.0.0.1/zzshare/y",
	}
	vars := map[string]string{"XDG_CONFIG_HOME": "/??/UNC/127.0.0.1/zzshare"}
	if runtime.GOOS == "windows" {
		dests["NT UNC"] = nt + `\y`
		dests["NT mixed"] = `\??/unc/127.0.0.1/zzshare/y`
		dests["NT drive"] = `\??\C:\x`
		dests["NT globalroot"] = `\??\GLOBALROOT\Device\Mup\127.0.0.1\zzshare\y`
		dests["APPDATA NT"] = `$APPDATA\y`
		dests["LOCALAPPDATA NT"] = "${LOCALAPPDATA}/y"
		dests["XDG NT"] = "$XDG_CONFIG_HOME/y"
		dests["NUL"] = "~/NUL"
		dests["COM1 parent"] = "~/x/COM1/y"
		dests["nul.txt"] = "~/nul.txt"
		dests["CONOUT$"] = "~/CONOUT$"
		dests["lpt superscript"] = "~/lpt\u00b9"
		vars = map[string]string{"XDG_CONFIG_HOME": nt, "APPDATA": `/??/UNC/127.0.0.1/zzshare`, "LOCALAPPDATA": nt}
	} else {
		dests["XDG NT"] = "$XDG_CONFIG_HOME/y"
	}
	for name, dest := range dests {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.svc(t, `{"src": ".zshrc", "dest": "`+strings.ReplaceAll(dest, `\`, `\\`)+`"}`)
			s.Env = func(k string) string {
				for n, v := range vars {
					if strings.EqualFold(k, n) {
						return v
					}
				}
				return w.env(k)
			}
			hits := noRemoteLookups(t)
			check := w.guardedState(t)
			defer check()
			for _, dry := range []bool{true, false} {
				res, err := s.Link(context.Background(), LinkOptions{DryRun: dry, Copy: true})
				if err != nil || len(res.Plan.Items) != 1 || res.Plan.Items[0].State != StateRefused || res.Failed() != 1 {
					t.Errorf("dry %v: not refused: %v %+v", dry, err, res.Plan.Items)
				}
			}
			if len(*hits) > 0 {
				t.Errorf("looked up NT, network or device paths: %q", *hits)
			}
		})
	}
	if runtime.GOOS == "windows" {
		// a source that names a device is refused before it is looked up
		w := newWorld(t)
		s := w.svc(t, `{"src": "x/CON", "dest": "~/a"}, {"src": "aux.txt", "dest": "~/b"}`)
		hits := noRemoteLookups(t)
		p, err := s.Plan("")
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Items {
			if it.State != StateRefused || !strings.Contains(it.Detail, "device") {
				t.Errorf("src %s: %s (%s)", it.Link.Src, it.State, it.Detail)
			}
		}
		if len(*hits) > 0 {
			t.Errorf("looked up device names: %q", *hits)
		}
	}
	for _, p := range []string{`\??\x`, `/??/x`, `\??`} {
		if !isRemotePath(p) {
			t.Errorf("isRemotePath(%q) = false", p)
		}
	}
	for _, p := range []string{`\?x`, `\x\??\y`, `/home/??/x`} {
		if isRemotePath(p) {
			t.Errorf("isRemotePath(%q) = true", p)
		}
	}
}

// F9: pull refuses a repository whose remote URL (or a branch's remote given
// as a URL) uses a git remote helper, before git pull runs (fd::17 waits for
// ever).
func TestPullRefusesRemoteHelperRemotes(t *testing.T) {
	w := newWorld(t)
	env := isolatedGitEnv(t)
	safe := append(append([]string(nil), env...), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")
	cases := map[string]func(r, branch string){
		"remote url fd": func(r, branch string) {
			runGit(t, env, "-C", r, "remote", "add", "origin", "fd::17")
			runGit(t, env, "-C", r, "config", "branch."+branch+".remote", "origin")
		},
		"pushurl": func(r, branch string) {
			runGit(t, env, "-C", r, "remote", "add", "origin", filepath.Join(t.TempDir(), "nope"))
			runGit(t, env, "-C", r, "config", "remote.origin.pushurl", " ext::sh -c x")
			runGit(t, env, "-C", r, "config", "branch."+branch+".remote", "origin")
		},
		"branch remote is a url": func(r, branch string) {
			runGit(t, env, "-C", r, "config", "branch."+branch+".remote", "envmgr-test-helper::127.0.0.1")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
			branch := runGit(t, env, "-C", r, "rev-parse", "--abbrev-ref", "HEAD")
			setup(r, branch)
			runGit(t, env, "-C", r, "config", "branch."+branch+".merge", "refs/heads/"+branch)
			s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var out bytes.Buffer
			_, err := s.Pull(ctx, r, &out, GitOptions{Env: safe, NoPrompt: true})
			if err == nil || !strings.Contains(err.Error(), "remote helper") {
				t.Errorf("pull: %v\n%s", err, out.String())
			}
			if out.Len() != 0 {
				t.Errorf("git pull ran: %q", out.String())
			}
		})
	}
}

// Cosmetic: a filesystem root as the repository folder says so (on Windows
// it said "cannot read the real name of C:\"); a JSON error names its line
// and stays a *json.SyntaxError; a missing manifest matches fs.ErrNotExist.
func TestRepoRootAndManifestMessages(t *testing.T) {
	w := newWorld(t)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	root := filepath.VolumeName(w.root) + string(filepath.Separator)
	if err := s.CheckRepoDir(root); err == nil || !strings.Contains(err.Error(), "filesystem root") {
		t.Errorf("root %s: %v", root, err)
	}
	dir := filepath.Join(w.root, "badjson")
	write(t, filepath.Join(dir, ManifestFile), "{\n  // a comment\n  \"links\": [\n    {\"src\": \"a\" \"dest\": \"~/a\"}\n  ]\n}\n")
	_, err := LoadManifest(dir)
	if err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("syntax error: %v", err)
	}
	if _, err := LoadManifest(filepath.Join(w.root, "nothing")); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "links") {
		t.Errorf("missing manifest: %v", err)
	}
}

// F1 (destination side): a junction or other reparse point where a copy was
// recorded is not taken for envmgr's copy, and unlink --force leaves it.
func TestJunctionAtCopyDestinationIsNotACopy(t *testing.T) {
	w := newWorld(t)
	target := filepath.Join(w.root, "elsewhere")
	write(t, filepath.Join(target, "kept"), "keep me")
	dest := filepath.Join(w.home, "nv")
	junction(t, dest, target)
	s := w.svc(t, `{"src": "keys", "dest": "~/nv"}`)
	if err := s.Store.SaveApplied(Applied{Links: []AppliedLink{{Src: filepath.Join(w.repo, "keys"), Dest: dest, Mode: "copy"}}}); err != nil {
		t.Fatal(err)
	}
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	if st := p.Items[0].State; st == StateCopied || st == StateOK {
		t.Errorf("a junction counts as envmgr's copy: %s (%s)", st, p.Items[0].Detail)
	}
	res, err := s.Unlink(context.Background(), UnlinkOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dest); err != nil {
		t.Errorf("unlink --force removed the junction: %+v", res.Actions)
	}
	if b, err := os.ReadFile(filepath.Join(target, "kept")); err != nil || string(b) != "keep me" {
		t.Errorf("the junction's target changed: %v", err)
	}
}
