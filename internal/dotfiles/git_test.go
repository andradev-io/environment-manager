package dotfiles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gitEnv is an environment where git reads no configuration of the user or
// the system (an empty global file, given as globalConfig) and no protocol
// override.
func gitEnv(t *testing.T, globalConfig string) []string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "GIT_SSH_COMMAND", "GIT_SSH", "GIT_ALLOW_PROTOCOL", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_TERMINAL_PROMPT", "GIT_DIR", "GIT_WORK_TREE":
			continue
		}
		env = append(env, kv)
	}
	if globalConfig == "" {
		globalConfig = filepath.Join(t.TempDir(), "gitconfig")
		write(t, globalConfig, "")
	}
	// git commands run by envmgr keep only some variables (gitEnviron), not
	// GIT_CONFIG_GLOBAL: a temp HOME holding the same file keeps them away
	// from the user's own configuration too.
	home := t.TempDir()
	b, err := os.ReadFile(globalConfig)
	if err != nil {
		t.Fatal(err)
	}
	// safe.directory: a runner's temp folders may be owned by another user
	write(t, filepath.Join(home, ".gitconfig"), string(b)+"\n[safe]\n\tdirectory = *\n")
	var kept []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HOME", "USERPROFILE", "XDG_CONFIG_HOME":
			continue
		}
		kept = append(kept, kv)
	}
	return append(kept, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+globalConfig, "HOME="+home, "USERPROFILE="+home)
}

// localRepo commits the files of a world's repository into a new local git
// repository and returns its path.
func localRepo(t *testing.T, env []string, links string) string {
	t.Helper()
	src := t.TempDir()
	write(t, filepath.Join(src, ".zshrc"), "# zsh")
	write(t, filepath.Join(src, ManifestFile), `{"links": [`+links+`]}`)
	for _, a := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", append([]string{"-c", "safe.directory=*", "-C", src}, a...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git %v: %v %s", a, err, out)
		}
	}
	return src
}

func TestServiceCloneRegistersAndPulls(t *testing.T) {
	w := newWorld(t)
	env := gitEnv(t, "")
	src := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	def, err := s.DefaultCloneDest()
	if err != nil || !samePath(def, filepath.Join(w.home, "dotfiles")) {
		t.Fatalf("default dest %s %v", def, err)
	}
	dest := filepath.Join(w.root, "cloned")
	var out bytes.Buffer
	cfg, err := s.Clone(context.Background(), src, dest, &out, GitOptions{Env: env, NoPrompt: true})
	if err != nil {
		t.Fatalf("clone: %v\n%s", err, out.String())
	}
	if saved, ok, _ := s.Store.LoadConfig(); !ok || !samePath(saved.Dir, dest) || saved.Source != src || cfg != saved {
		t.Fatalf("registered %+v, returned %+v", saved, cfg)
	}
	if _, err := s.Clone(context.Background(), src, dest, &out, GitOptions{Env: env}); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("clone into a non-empty folder: %v", err)
	}
	if repo, err := s.Pull(context.Background(), "", &out, GitOptions{Env: env, NoPrompt: true}); err != nil || !samePath(repo, dest) {
		t.Fatalf("pull: %s %v\n%s", repo, err, out.String())
	}
}

func TestCloneStopsOnCancel(t *testing.T) {
	w := newWorld(t)
	env := gitEnv(t, "")
	src := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	s := Service{Store: Store{Dir: w.envmgr}, Home: w.home, RealHome: w.realHome, Env: w.env}
	_, err := s.Clone(cancelled(), src, filepath.Join(w.root, "c"), &bytes.Buffer{}, GitOptions{Env: env})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("clone with a cancelled context: %v", err)
	}
	if _, ok, _ := s.Store.LoadConfig(); ok {
		t.Fatal("registered after a cancelled clone")
	}
}

// git's default rules refuse the ext:: transport, which would run a command;
// envmgr relies on them and must not loosen them.
func TestCloneExtSourceRunsNothing(t *testing.T) {
	env := gitEnv(t, "")
	marker := filepath.Join(t.TempDir(), "ran")
	src := "ext::sh -c touch% " + filepath.ToSlash(marker)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	err := Clone(ctx, src, filepath.Join(t.TempDir(), "c"), &bytes.Buffer{}, GitOptions{Env: env, NoPrompt: true})
	if err == nil {
		t.Fatal("ext:: clone succeeded")
	}
	if exists(marker) {
		t.Fatal("the ext:: command ran")
	}
}

// noPromptEnv is noPromptEnvWith for a run that is not hardened (the
// overrides of every run): what an unattended local clone or pull gets.
func noPromptEnv(ctx context.Context, env []string, repo string) []string {
	return noPromptEnvWith(ctx, env, repo, GitOptions{})
}

func TestNoPromptEnv(t *testing.T) {
	env := gitEnv(t, "")
	got := noPromptEnv(context.Background(), env, "")
	if lookupEnv(got, "GIT_TERMINAL_PROMPT") != "0" || lookupEnv(got, "GIT_SSH_COMMAND") != "ssh -o BatchMode=yes" {
		t.Fatalf("plain: prompt %q ssh %q", lookupEnv(got, "GIT_TERMINAL_PROMPT"), lookupEnv(got, "GIT_SSH_COMMAND"))
	}
	own := append(append([]string(nil), env...), "GIT_SSH_COMMAND=myssh -i key")
	if got := noPromptEnv(context.Background(), own, ""); lookupEnv(got, "GIT_SSH_COMMAND") != "myssh -i key" {
		t.Fatalf("the user's GIT_SSH_COMMAND was replaced: %q", lookupEnv(got, "GIT_SSH_COMMAND"))
	}
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	write(t, cfg, "[core]\n\tsshCommand = myssh\n")
	withCfg := gitEnv(t, cfg)
	if got := noPromptEnv(context.Background(), withCfg, ""); lookupEnv(got, "GIT_SSH_COMMAND") != "" || lookupEnv(got, "GIT_TERMINAL_PROMPT") != "0" {
		t.Fatalf("core.sshCommand was overridden: %q", lookupEnv(got, "GIT_SSH_COMMAND"))
	}

	// A repository's own core.sshCommand counts for a pull in it, never for a
	// clone started from inside it.
	r := localRepo(t, env, `{"src": ".zshrc", "dest": "~/.zshrc"}`)
	cmd := exec.Command("git", "-c", "safe.directory=*", "-C", r, "config", "core.sshCommand", "repossh")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git config: %v %s", err, out)
	}
	safe := append(append([]string(nil), env...), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=safe.directory", "GIT_CONFIG_VALUE_0=*")
	if got := noPromptEnv(context.Background(), safe, r); lookupEnv(got, "GIT_SSH_COMMAND") != "" {
		t.Fatalf("pull: the repository's core.sshCommand was overridden: %q", lookupEnv(got, "GIT_SSH_COMMAND"))
	}
	t.Chdir(r)
	if got := noPromptEnv(context.Background(), safe, ""); lookupEnv(got, "GIT_SSH_COMMAND") != "ssh -o BatchMode=yes" {
		t.Fatalf("clone: the configuration of the current folder's repository was used: %q", lookupEnv(got, "GIT_SSH_COMMAND"))
	}
}
