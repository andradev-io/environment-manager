package dotfiles

import (
	"errors"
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
		"GIT_CONFIG=/elsewhere/config",     // git config reads only this file
		"Git_Common_Dir=/elsewhere/common", // the repository's config, refs and objects elsewhere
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
