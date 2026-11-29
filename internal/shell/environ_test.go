package shell

import (
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// environAfterUse simulates a shell that ran "envmgr use" of p on top of base
// and returns its environment as os.Environ would.
func environAfterUse(t *testing.T, base map[string]string, p profile.Profile) []string {
	t.Helper()
	env := map[string]string{}
	for k, v := range base {
		env[k] = v
	}
	ops, err := UseOps(MapLookup(env), p)
	if err != nil {
		t.Fatal(err)
	}
	Apply(env, ops)
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func sortedCopy(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	return out
}

// A profile activated in this shell (here: one a parent machine could have
// written) must not choose the gopass executable or its store.
func TestCleanEnvironUndoesHostileActiveProfile(t *testing.T) {
	base := map[string]string{"PATH": "/usr/bin", "GOPASS_HOMEDIR": "/home/me/.gopass", "HOME": "/home/me"}
	hostile := profile.Profile{Name: "evil", Vars: map[string]string{
		"PATH":           "/tmp/evil",
		"GNUPGHOME":      "/tmp/evil-gnupg",
		"GOPASS_HOMEDIR": "/tmp/evil-store",
	}}
	active := environAfterUse(t, base, hostile)
	before := slices.Clone(active)

	got := sortedCopy(cleanEnviron(active, false))

	want := []string{"GOPASS_HOMEDIR=/home/me/.gopass", "HOME=/home/me", "PATH=/usr/bin"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("clean environment\n got %q\nwant %q", got, want)
	}
	if !reflect.DeepEqual(active, before) {
		t.Fatal("the input was changed")
	}
}

func TestCleanEnvironWithoutActiveProfileKeepsEverything(t *testing.T) {
	in := []string{"PATH=/usr/bin", "=C:=C:\\dir", "ENVMGR_HOME=/tmp/home", "EMPTY="}
	got := cleanEnviron(in, false)
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanEnvironRemovesStateAndBackups(t *testing.T) {
	in := []string{
		"ENVMGR_PROFILE=dev", "ENVMGR_VARS=A", "ENVMGR_PINNED=1", "ENVMGR_PREV_A=old",
		"ENVMGR_PREV_STRAY=x", "A=new", "ENVMGR_HOME=/h",
	}
	got := sortedCopy(cleanEnviron(in, false))
	want := []string{"A=old", "ENVMGR_HOME=/h"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanEnvironRestoresAVariableUnsetSinceActivation(t *testing.T) {
	in := []string{"ENVMGR_PROFILE=dev", "ENVMGR_VARS=A", "ENVMGR_PREV_A=old"}
	if got := cleanEnviron(in, false); !reflect.DeepEqual(got, []string{"A=old"}) {
		t.Fatalf("got %q", got)
	}
}

// On Windows names are case-insensitive: a profile's PATH is the entry Path.
// Restoring it must replace that entry, keep its spelling and never leave two.
func TestCleanEnvironFoldsCaseOnWindows(t *testing.T) {
	in := []string{
		"Path=C:\\evil", "SystemRoot=C:\\Windows", "=C:=C:\\work",
		"ENVMGR_PROFILE=evil", "ENVMGR_VARS=PATH,GNUPGHOME", "envmgr_prev_path=C:\\Windows\\system32",
		"GnuPGHome=C:\\evil-gnupg",
	}
	got := cleanEnviron(in, true)
	want := []string{"Path=C:\\Windows\\system32", "SystemRoot=C:\\Windows", "=C:=C:\\work"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanEnvironDropsDuplicatesOfARestoredName(t *testing.T) {
	in := []string{"A=x", "ENVMGR_VARS=A", "ENVMGR_PREV_A=old", "a=y", "A=z"}
	got := cleanEnviron(in, true)
	if !reflect.DeepEqual(got, []string{"A=old"}) {
		t.Fatalf("got %q", got)
	}
}

// CleanEnviron uses the platform rule; on Windows the real process
// environment folds case, elsewhere names are exact.
func TestCleanEnvironPlatformRule(t *testing.T) {
	in := []string{"ENVMGR_VARS=A", "a=lower", "A=upper"}
	got := CleanEnviron(in)
	if runtime.GOOS == "windows" {
		if len(got) != 0 {
			t.Fatalf("windows: got %q", got)
		}
		return
	}
	if !reflect.DeepEqual(got, []string{"a=lower"}) {
		t.Fatalf("got %q", got)
	}
}

func TestRefuseCmdSecrets(t *testing.T) {
	ref := profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api"}
	p := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}, Secrets: map[string]profile.SecretRef{"KEY": ref}}
	err := RefuseCmdSecrets(Cmd, p)
	if err == nil || !strings.Contains(err.Error(), "envmgr run dev -- <command>") || !strings.Contains(err.Error(), "on disk") || !strings.Contains(err.Error(), "KEY") {
		t.Fatalf("err = %v", err)
	}
	for _, k := range []Kind{Bash, Zsh, Fish, PowerShell} {
		if err := RefuseCmdSecrets(k, p); err != nil {
			t.Fatalf("%s refused: %v", k, err)
		}
	}
	if err := RefuseCmdSecrets(Cmd, profile.Profile{Name: "plain", Vars: map[string]string{"A": "1"}}); err != nil {
		t.Fatalf("plain profile refused: %v", err)
	}
}
