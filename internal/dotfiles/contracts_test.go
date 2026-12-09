package dotfiles

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Phase E contracts (C0): the plan id form, the remote git environment and
// the stubs that refuse until their work package builds them.

func TestValidPlanID(t *testing.T) {
	good := strings.Repeat("0123456789abcdef", 4)
	if !ValidPlanID(good) {
		t.Fatalf("%q refused", good)
	}
	for _, bad := range []string{
		"",
		good[:63],
		good + "0",
		strings.ToUpper(good),
		good[:63] + "g",
		good[:63] + " ",
		" " + good[:63],
		good[:32] + "-" + good[33:],
		strings.Repeat("é", 32),
	} {
		if ValidPlanID(bad) {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestRemoteGitEnv(t *testing.T) {
	in := []string{
		"PATH=/bin",
		"HOME=/home/u",
		"GIT_CONFIG_PARAMETERS='core.hooksPath'='/x'",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=core.fsmonitor",
		"GIT_CONFIG_VALUE_0=/bin/evil",
		"GIT_CONFIG_KEY_17=x",
		"git_dir=/elsewhere",
		"GIT_WORK_TREE=/w",
		"GIT_INDEX_FILE=/i",
		"GIT_OBJECT_DIRECTORY=/o",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=/a",
		"GIT_ALLOW_PROTOCOL=ext:https",
		"GIT_ASKPASS=/bin/ask",
		"SSH_ASKPASS=/bin/ask",
		"GIT_CONFIG_GLOBAL=/tmp/gc",
		"GIT_SSH_COMMAND=ssh -i k",
	}
	orig := slices.Clone(in)
	got := RemoteGitEnv(in)
	if !slices.Equal(in, orig) {
		t.Fatal("RemoteGitEnv changed its input")
	}
	want := map[string]string{
		"PATH":                "/bin",
		"HOME":                "/home/u",
		"GIT_CONFIG_GLOBAL":   "/tmp/gc",
		"GIT_SSH_COMMAND":     "ssh -i k",
		"GIT_ALLOW_PROTOCOL":  "https:ssh:file",
		"GIT_OPTIONAL_LOCKS":  "0",
		"GIT_ASKPASS":         "",
		"SSH_ASKPASS":         "",
		"SSH_ASKPASS_REQUIRE": "never",
		"GCM_INTERACTIVE":     "never",
	}
	seen := map[string]bool{}
	for _, kv := range got {
		k, v, _ := strings.Cut(kv, "=")
		w, ok := want[k]
		if !ok {
			t.Fatalf("RemoteGitEnv kept %q", kv)
		}
		if v != w {
			t.Fatalf("%s=%q, want %q", k, v, w)
		}
		if seen[k] {
			t.Fatalf("%s appears twice", k)
		}
		seen[k] = true
	}
	if len(seen) != len(want) {
		t.Fatalf("RemoteGitEnv gave %v, want every key of %v", got, want)
	}
	if got := RemoteGitEnv(nil); len(got) != 6 {
		t.Fatalf("RemoteGitEnv(nil) = %v, want only the six fixed variables", got)
	}
}

// Until E-1 builds plan ids, a Link that asks for one is refused before the
// lock and before any write; ExpectPlan with DryRun is always refused.
func TestLinkPlanIDStubRefuses(t *testing.T) {
	dir := t.TempDir()
	s := Service{Store: Store{Dir: dir}, Home: t.TempDir(), RealHome: t.TempDir()}
	id := strings.Repeat("a", 64)
	for _, opt := range []LinkOptions{
		{ExpectPlan: id},
		{ExpectPlan: id, DryRun: true},
		{WantPlanID: true, DryRun: true},
		{WantPlanID: true},
	} {
		res, err := s.Link(context.Background(), opt)
		if err == nil || res.PlanID != "" || len(res.Actions) != 0 {
			t.Fatalf("%+v: res %+v err %v, want a refusal", opt, res, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, LockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused Link touched the lock file: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the refused Link wrote into ENVMGR_HOME: %v %v", entries, err)
	}
}

// Until E-1 builds the hardening, a hardened git call is refused before git
// runs (no query, no clone folder).
func TestHardenedGitStubRefuses(t *testing.T) {
	repo := t.TempDir()
	if err := Pull(context.Background(), repo, io.Discard, GitOptions{Hardened: true}); !errors.Is(err, errHardenedNotImplemented) {
		t.Fatalf("hardened Pull: %v", err)
	}
	dest := filepath.Join(t.TempDir(), "clone")
	if err := Clone(context.Background(), "https://example.invalid/r.git", dest, io.Discard, GitOptions{Hardened: true}); !errors.Is(err, errHardenedNotImplemented) {
		t.Fatalf("hardened Clone: %v", err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused clone made its folder: %v", err)
	}
	if _, err := (Service{Store: Store{Dir: t.TempDir()}}).RepoState(context.Background(), repo, GitOptions{}); err == nil {
		t.Fatal("the RepoState stub answered without an error")
	}
}

// Store.Lock keeps its messages after the move to internal/filelock.
func TestStoreLockMessagesAfterMove(t *testing.T) {
	dir := t.TempDir()
	st := Store{Dir: dir}
	unlock, err := st.Lock()
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Lock()
	p := filepath.Join(dir, LockFile)
	if !errors.Is(err, ErrLocked) || err.Error() != ErrLocked.Error()+" ("+p+")" {
		t.Fatalf("busy: %v", err)
	}
	unlock()

	// a folder where the lock file belongs cannot be opened as the lock
	odd := t.TempDir()
	if err := os.Mkdir(filepath.Join(odd, LockFile), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = Store{Dir: odd}.Lock()
	if err == nil || !strings.HasPrefix(err.Error(), "opening the dotfiles lock: ") || errors.Is(err, ErrLocked) {
		t.Fatalf("open failure: %v", err)
	}
	if runtime.GOOS != "windows" && !strings.Contains(err.Error(), LockFile) {
		t.Fatalf("open failure does not name the file: %v", err)
	}
	if _, err := (Store{}).Lock(); err == nil || err.Error() != "dotfiles: no envmgr home folder to keep the lock in" {
		t.Fatalf("no folder: %v", err)
	}
}
