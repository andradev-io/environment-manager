package dotfiles

// Regression tests for the second dotfiles security round (F2 git output
// redaction, F3 network and device paths, F4 variables in destinations, F7
// clone and register destinations, F9 git remote helpers). Each one failed on
// the code before its fix. Everything runs in temp folders; git only talks to
// local repositories or to a closed port on 127.0.0.1, with no user or system
// configuration and no proxy.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// isolatedGitEnv is gitEnv without proxy settings, so a URL on 127.0.0.1 is
// never sent anywhere else.
func isolatedGitEnv(t *testing.T) []string {
	t.Helper()
	var env []string
	for _, kv := range gitEnv(t, "") {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "GIT_PROXY_COMMAND", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_TRACE", "GIT_CURL_VERBOSE", "GIT_TRACE_CURL":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "NO_PROXY=*")
}

func runGit(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "safe.directory=*"}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// F2: whatever git prints about the source (here: it cannot reach it) never
// shows its credentials, query values or fragment.
func TestGitOutputIsRedacted(t *testing.T) {
	env := isolatedGitEnv(t)
	missing := filepath.ToSlash(filepath.Join(t.TempDir(), "nope", "x"))
	if !strings.HasPrefix(missing, "/") {
		missing = "/" + missing
	}
	cases := map[string]string{
		"QuerySecret1": "https://127.0.0.1:1/x.git?token=QuerySecret1",
		"FragSecret2":  "https://127.0.0.1:1/x.git#FragSecret2",
		"BareSecret3":  "https://127.0.0.1:1/x.git?BareSecret3",
		"PassSecret4":  "https://me:PassSecret4@127.0.0.1:1/x.git",
		"TokSecret5":   "https://TokSecret5@127.0.0.1:1/x.git",
		"FileSecret6":  "file://" + missing + "?token=FileSecret6",
		"FileFrag12":   "file://" + missing + "#FileFrag12",
		"FileBare13":   "file://" + missing + "?FileBare13",
	}
	for secret, src := range cases {
		t.Run(secret, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			var out bytes.Buffer
			err := Clone(ctx, src, filepath.Join(t.TempDir(), "c"), &out, GitOptions{Env: env, NoPrompt: true})
			if err == nil {
				t.Fatal("clone succeeded")
			}
			if errors.Is(err, context.DeadlineExceeded) {
				// WSL can drop a connection to a closed port instead of
				// refusing it: git then printed only "Cloning into ..."
				t.Logf("git did not finish in time: %s", out.String())
			}
			if out.Len() == 0 {
				t.Fatal("git printed nothing; the test needs its error message")
			}
			if strings.Contains(out.String(), secret) || strings.Contains(err.Error(), secret) {
				t.Fatalf("the secret reached the output:\n%s\nerror: %v", out.String(), err)
			}
		})
	}
}

// F2: pull prints the stored remote URL; it is redacted too.
func TestPullOutputIsRedacted(t *testing.T) {
	w := newWorld(t)
	env := isolatedGitEnv(t)
	r := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	const secret = "PullSecret7"
	// a missing local path: no network at all (in WSL a connection to a
	// closed port on 127.0.0.1 can hang instead of being refused)
	missing := filepath.ToSlash(filepath.Join(t.TempDir(), "nope", "x"))
	if !strings.HasPrefix(missing, "/") {
		missing = "/" + missing
	}
	url := "file://" + missing + "?token=" + secret
	branch := runGit(t, env, "-C", r, "rev-parse", "--abbrev-ref", "HEAD")
	runGit(t, env, "-C", r, "remote", "add", "origin", url)
	runGit(t, env, "-C", r, "config", "branch."+branch+".remote", "origin")
	runGit(t, env, "-C", r, "config", "branch."+branch+".merge", "refs/heads/"+branch)
	safe := append(append([]string(nil), env...), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")

	for name, s := range map[string]Service{
		"unregistered": {Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env},
		"registered":   {Store: Store{Dir: filepath.Join(w.root, "em2")}, Home: w.home, RealHome: w.realHome, Env: w.env},
	} {
		t.Run(name, func(t *testing.T) {
			dir := r
			if name == "registered" {
				if err := s.Store.SaveConfig(Config{Dir: r, Source: url}); err != nil {
					t.Fatal(err)
				}
				dir = ""
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			var out bytes.Buffer
			_, err := s.Pull(ctx, dir, &out, GitOptions{Env: safe, NoPrompt: true})
			if err == nil {
				t.Fatal("pull from a closed port succeeded")
			}
			if out.Len() == 0 {
				t.Fatal("git printed nothing; the test needs its error message")
			}
			if strings.Contains(out.String(), secret) || strings.Contains(err.Error(), secret) {
				t.Fatalf("the secret reached the output:\n%s\nerror: %v", out.String(), err)
			}
		})
	}
}

// F9: a git remote helper ("<name>::") is refused before git runs; fd::17
// made git wait for ever.
func TestCloneRefusesRemoteHelpers(t *testing.T) {
	w := newWorld(t)
	env := isolatedGitEnv(t)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	for _, src := range []string{"fd::17", "FD::17/x", "ext::sh", "my-helper.v2+x::addr", "origin::https://h/a", "testgit::" + w.repo} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		dest := filepath.Join(w.root, "c-"+fmt.Sprint(len(src)))
		start := time.Now()
		var out bytes.Buffer
		_, err := s.Clone(ctx, src, dest, &out, GitOptions{Env: env, NoPrompt: true})
		cancel()
		if err == nil || !strings.Contains(err.Error(), "remote helper") {
			t.Errorf("%s: %v (after %s)\n%s", src, err, time.Since(start), out.String())
		}
		if out.Len() != 0 || exists(dest) {
			t.Errorf("%s: git ran (output %q, dest made: %v)", src, out.String(), exists(dest))
		}
		if _, ok, _ := s.Store.LoadConfig(); ok {
			t.Fatalf("%s: registered", src)
		}
	}
}

// remoteLike reports whether p starts with two path separators (a UNC,
// device or //host path) or with \??\ (an NT path, either separator), or (on
// Windows) has an element that names a device (NUL, COM1, CON.txt...).
func remoteLike(p string) bool {
	sep := func(c byte) bool { return c == '\\' || c == '/' }
	if len(p) >= 2 && sep(p[0]) && sep(p[1]) {
		return true
	}
	if len(p) >= 3 && sep(p[0]) && p[1] == '?' && p[2] == '?' && (len(p) == 3 || sep(p[3])) {
		return true
	}
	return runtime.GOOS == "windows" && testDeviceIn(p)
}

// testDeviceIn is the test's own list of Windows device names (any element,
// any extension).
func testDeviceIn(p string) bool {
	for _, e := range strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' }) {
		if i := strings.IndexAny(e, ".:"); i >= 0 {
			e = e[:i]
		}
		switch u := strings.ToUpper(strings.TrimRight(e, " ")); u {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return true
		default:
			if len(u) > 3 && (strings.HasPrefix(u, "COM") || strings.HasPrefix(u, "LPT")) {
				if d := u[3:]; len(d) == 1 && d[0] >= '0' && d[0] <= '9' || d == "¹" || d == "²" || d == "³" {
					return true
				}
			}
		}
	}
	return false
}

// noRemoteLookups makes every file-system call of the package on a network or
// device path fail (it is never made) and records it.
func noRemoteLookups(t *testing.T) *[]string {
	t.Helper()
	var hits []string
	fsGate = func(p string) error {
		if remoteLike(p) {
			hits = append(hits, p)
			return errors.New("test: network lookup blocked")
		}
		return nil
	}
	t.Cleanup(func() { fsGate = nil })
	return &hits
}

// F3: a destination on the network (UNC), a device path or //host/share is
// refused before anything looks it up, also when it appears only after a
// variable is expanded.
func TestNetworkDestinationsRefusedBeforeLookup(t *testing.T) {
	dests := []string{"//127.0.0.1/share/x", "$XDG_CONFIG_HOME/x", "${XDG_DATA_HOME}/y"}
	if runtime.GOOS == "windows" {
		dests = append(dests, `\\127.0.0.1\share\x`, `\\?\C:\x`, `\\.\C:\x`, `\\?\UNC\127.0.0.1\share\x`, `/\127.0.0.1\share\x`, "$APPDATA/x", "$LOCALAPPDATA/x")
	}
	for _, dest := range dests {
		t.Run(dest, func(t *testing.T) {
			w := newWorld(t)
			s := w.svc(t, `{"src": ".zshrc", "dest": "`+strings.ReplaceAll(dest, `\`, `\\`)+`"}`)
			s.Env = func(k string) string {
				switch strings.ToUpper(k) {
				case "XDG_CONFIG_HOME", "XDG_DATA_HOME", "APPDATA", "LOCALAPPDATA":
					if runtime.GOOS == "windows" {
						return `\\127.0.0.1\share`
					}
					return "//127.0.0.1/share"
				}
				return w.env(k)
			}
			hits := noRemoteLookups(t)
			check := w.guardedState(t)
			defer check()
			for _, dry := range []bool{true, false} {
				res, err := s.Link(context.Background(), LinkOptions{DryRun: dry, Copy: true})
				if err != nil || len(res.Plan.Items) != 1 || res.Plan.Items[0].State != StateRefused || res.Failed() != 1 {
					t.Errorf("dry %v: not refused: %v %+v %+v", dry, err, res.Plan.Items, res.Actions)
				}
			}
			if len(*hits) > 0 {
				t.Errorf("looked up network or device paths: %q", *hits)
			}
		})
	}
}

// F3: a link in the repository or in a destination's parents that leads to the
// network is not followed (Windows: following it opens an SMB connection).
func TestLinksToTheNetworkAreNotFollowed(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a //host link target is a local path outside Windows")
	}
	w := newWorld(t)
	mklinkD := func(link, target string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(link), 0o755)
		if out, err := exec.Command("cmd", "/c", "mklink", "/D", link, target).CombinedOutput(); err != nil {
			t.Skipf("mklink /D (needs Developer Mode): %v %s", err, out)
		}
	}
	mklinkD(filepath.Join(w.repo, "net"), `\\127.0.0.1\share`)
	mklinkD(filepath.Join(w.home, "netdir"), `\\127.0.0.1\share`)
	mklinkD(filepath.Join(w.home, ".zshrc"), `\\127.0.0.1\share\z`)
	mklinkD(filepath.Join(w.home, "netdir2"), `\\127.0.0.1\share`)
	s := w.svc(t, `{"src": "net", "dest": "~/a"}, {"src": "net/x", "dest": "~/b"}, {"src": ".zshrc", "dest": "~/netdir/c"}, {"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "keys", "dest": "~/netdir2"}`)
	hits := noRemoteLookups(t)
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items[:3] {
		if it.State != StateRefused {
			t.Errorf("%s -> %s: %s (%s), want refused", it.Link.Src, it.Link.Dest, it.State, it.Detail)
		}
	}
	// a destination that is itself a link to the network is what link would
	// move to a backup: it is not followed
	for _, it := range p.Items[3:] {
		if it.State != StateWrongLink {
			t.Errorf("%s (a link to the network): %s (%s), want wrong-link", it.Link.Dest, it.State, it.Detail)
		}
	}
	if len(*hits) > 0 {
		t.Errorf("looked up network paths: %q", *hits)
	}
}

// F4: only path variables are expanded; any other variable refuses its entry
// by name and its value never shows (status) or becomes a file name (link).
func TestDestExpandsOnlyPathVariables(t *testing.T) {
	const value = "VarValueSecret8"
	w := newWorld(t)
	xdg := filepath.Join(w.home, "xdgconf")
	s := w.svc(t, `{"src": "keys", "dest": "~/x-$MYTOKEN"}, {"src": "sel", "dest": "~/y-${MYTOKEN}"}, {"src": "prof", "dest": "~/z-${MYTOKEN:-a}"}, {"src": ".zshrc", "dest": "$XDG_CONFIG_HOME/rc"}`)
	s.Env = func(k string) string {
		switch k {
		case "MYTOKEN":
			return value
		case "XDG_CONFIG_HOME":
			return xdg
		}
		return w.env(k)
	}
	check := w.guardedState(t)
	defer check()
	p, err := s.Plan("")
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	var out bytes.Buffer
	WriteItems(&out, p.Items)
	if strings.Contains(out.String(), value) {
		t.Errorf("status shows the variable's value:\n%s", out.String())
	}
	for _, it := range p.Items[:3] {
		if it.State != StateRefused || !strings.Contains(it.Detail, "MYTOKEN") {
			t.Errorf("%s: %s (%s), want refused naming MYTOKEN", it.Link.Dest, it.State, it.Detail)
		}
	}
	if it := p.Items[3]; !samePath(it.Dest, filepath.Join(xdg, "rc")) || it.State != StateMissing {
		t.Errorf("$XDG_CONFIG_HOME/rc: %s %s (%s)", it.Dest, it.State, it.Detail)
	}
	res, err := s.Link(context.Background(), LinkOptions{Copy: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed() != 3 {
		t.Errorf("%d failed, want 3: %+v", res.Failed(), res.Actions)
	}
	out.Reset()
	WriteActions(&out, res.Actions)
	if strings.Contains(out.String(), value) {
		t.Errorf("link output shows the variable's value:\n%s", out.String())
	}
	ents, _ := os.ReadDir(w.home)
	for _, e := range ents {
		if strings.Contains(e.Name(), value) {
			t.Errorf("link created %s", e.Name())
		}
	}
}

// F4: every syntax the expansion knows follows the rule.
func TestExpandDestRefusesOtherVariables(t *testing.T) {
	home := t.TempDir()
	env := func(k string) string { return "SyntaxValue9" }
	for _, dest := range []string{"~/$MYTOKEN", "~/${MYTOKEN}", "~/${MYTOKEN:-x}", "~/${ MYTOKEN }", "~/$1", "~/$$", "~/${1}", "~/$*", "~/${}", "~/${HOME", "~/a$PATH"} {
		got, err := ExpandDest(dest, home, env)
		if err == nil {
			t.Errorf("%s accepted as %s", dest, got)
			continue
		}
		if strings.Contains(err.Error(), "SyntaxValue9") || strings.Contains(got, "SyntaxValue9") {
			t.Errorf("%s: the value shows: %q %v", dest, got, err)
		}
	}
}

// F7: a clone or register destination may not be, be inside or contain
// ENVMGR_HOME or the tools folder, nor be a filesystem root or a home (or
// above one); the real path counts. A repository under home still works.
func TestCloneAndRegisterRefuseProtectedFolders(t *testing.T) {
	w := newWorld(t)
	env := isolatedGitEnv(t)
	src := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	manifest := `{"links": [{"src": ".zshrc", "dest": "~/.zshrc"}]}`
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}

	profiles := filepath.Join(w.envmgr, "profiles")
	write(t, filepath.Join(profiles, ManifestFile), manifest)
	write(t, filepath.Join(w.tools, "repo", ManifestFile), manifest)
	write(t, filepath.Join(w.home, ManifestFile), manifest)
	write(t, filepath.Join(w.repo, ManifestFile), manifest)
	check := w.guardedState(t)
	vol := filepath.VolumeName(w.root) + string(filepath.Separator)
	register := map[string]string{
		"ENVMGR_HOME":        w.envmgr,
		"inside ENVMGR_HOME": profiles,
		"the tools folder":   filepath.Join(w.tools, "repo"),
		"home":               w.home,
		"above home":         w.root,
		"filesystem root":    vol,
	}
	if runtime.GOOS == "windows" {
		j := filepath.Join(w.root, "j")
		junction(t, j, w.envmgr)
		register["a junction to ENVMGR_HOME"] = filepath.Join(j, "profiles")
	}
	for name, dir := range register {
		if _, err := s.Register(dir); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Errorf("register %s (%s): %v", name, dir, err)
		}
	}
	clone := map[string]string{
		"inside ENVMGR_HOME":                   filepath.Join(w.envmgr, "repo"),
		"inside the tools":                     filepath.Join(w.tools, "new"),
		"containing ENVMGR_HOME, not yet made": filepath.Join(w.root, "fresh"),
	}
	for name, dest := range clone {
		svc := s
		if name == "containing ENVMGR_HOME, not yet made" {
			svc.Store.Dir = filepath.Join(dest, "envmgr")
		}
		var out bytes.Buffer
		if _, err := svc.Clone(context.Background(), src, dest, &out, GitOptions{Env: env, NoPrompt: true}); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Errorf("clone into %s (%s): %v", name, dest, err)
		}
		if exists(dest) {
			t.Errorf("clone into %s: git ran (%s exists)", name, dest)
		}
	}
	if _, ok, _ := s.Store.LoadConfig(); ok {
		t.Fatal("something was registered")
	}
	check()

	// still fine: a repository inside home, a clone into a new folder under home
	if _, err := s.Register(w.repo); err != nil {
		t.Fatalf("register a repository under home: %v", err)
	}
	var out bytes.Buffer
	if _, err := s.Clone(context.Background(), src, filepath.Join(w.home, "code", "dots"), &out, GitOptions{Env: env, NoPrompt: true}); err != nil {
		t.Fatalf("clone under home: %v\n%s", err, out.String())
	}
}
