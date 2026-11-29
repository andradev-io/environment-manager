package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/execpath"
)

func TestParseVersion(t *testing.T) {
	cases := map[string]struct {
		want version
		ok   bool
	}{
		"gopass 1.17.4 (abc) go1.24.0 linux amd64\n": {version{1, 17, 4}, true},
		"gopass v1.18.0-rc1":                         {version{1, 18, 0}, true},
		"gopass 2.0.1+build\nmore":                   {version{2, 0, 1}, true},
		"gopass 1.17":                                {version{}, false},
		"gopass 1.x.0":                               {version{}, false},
		"gopass +1.17.0":                             {version{}, false},
		"pass 1.17.0":                                {version{}, false},
		"":                                           {version{}, false},
		"\ngopass 1.17.0":                            {version{}, false},
	}
	for in, tc := range cases {
		got, ok := parseVersion(in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseVersion(%q) = %v, %v; want %v, %v", in, got, ok, tc.want, tc.ok)
		}
	}
	if !(version{1, 17, 0}).atLeast(minimumVersion) || (version{1, 16, 99}).atLeast(minimumVersion) || !(version{2, 0, 0}).atLeast(minimumVersion) {
		t.Error("atLeast compares wrongly")
	}
}

func TestChildEnvGPGOptions(t *testing.T) {
	cases := []struct {
		base []string
		want string
	}{
		{nil, "--pinentry-mode=error"},
		{[]string{"PASSWORD_STORE_GPG_OPTS=--homedir x"}, "--homedir x --pinentry-mode=error"},
		{[]string{"GOPASS_GPG_OPTS=", "PASSWORD_STORE_GPG_OPTS=--a"}, "--a --pinentry-mode=error"},
		{[]string{"GOPASS_GPG_OPTS=--b", "PASSWORD_STORE_GPG_OPTS=--a"}, "--b --pinentry-mode=error"},
		{[]string{"GOPASS_GPG_OPTS=--pinentry-mode=loopback"}, "--pinentry-mode=loopback --pinentry-mode=error"},
	}
	for _, tc := range cases {
		env := childEnv(tc.base, NeverPrompt, nil, "sentinel")
		if got, _ := execpath.LookupEnv(env, "GOPASS_GPG_OPTS"); got != tc.want {
			t.Errorf("base %q: GOPASS_GPG_OPTS = %q, want %q", tc.base, got, tc.want)
		}
		if count := countName(env, "GOPASS_GPG_OPTS"); count != 1 {
			t.Errorf("base %q: GOPASS_GPG_OPTS appears %d times", tc.base, count)
		}
	}
}

func TestChildEnvAgePassword(t *testing.T) {
	cases := map[string]struct {
		base []string
		want string
	}{
		"none":     {nil, "sentinel"},
		"empty":    {[]string{"GOPASS_AGE_PASSWORD="}, "sentinel"},
		"the user": {[]string{"GOPASS_AGE_PASSWORD=mine"}, "mine"},
	}
	for name, tc := range cases {
		env := childEnv(append(tc.base, "GOPASS_AGE_STDIN_PASSPHRASE=1"), NeverPrompt, nil, "sentinel")
		got, _ := execpath.LookupEnv(env, "GOPASS_AGE_PASSWORD")
		if got != tc.want || countName(env, "GOPASS_AGE_PASSWORD") != 1 {
			t.Errorf("%s: GOPASS_AGE_PASSWORD = %q, want %q once", name, got, tc.want)
		}
		if _, set := execpath.LookupEnv(env, "GOPASS_AGE_STDIN_PASSPHRASE"); set {
			t.Errorf("%s: GOPASS_AGE_STDIN_PASSPHRASE kept", name)
		}
	}
}

func TestChildEnvDoesNotChangeItsInput(t *testing.T) {
	base := make([]string, 2, 10)
	base[0], base[1] = "GOPASS_DEBUG=1", "A=b"
	before := slices.Clone(base)
	_ = childEnv(base, NeverPrompt, nil, "s")
	if !slices.Equal(base, before) || !slices.Equal(base[:cap(base)][2:4], []string{"", ""}) {
		t.Fatalf("childEnv wrote into its input: %q", base[:cap(base)])
	}
}

func TestNewAgeSentinelIsFresh(t *testing.T) {
	a, errA := newAgeSentinel()
	b, errB := newAgeSentinel()
	if errA != nil || errB != nil || a == b || len(a) < 40 {
		t.Fatalf("sentinels %q, %q (%v, %v)", a, b, errA, errB)
	}
}

func TestEnvNamesOnWindowsIgnoreCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	env := childEnv([]string{"gopass_debug_log_secrets=1", "Gopass_Config_Key_0=x", "=C:=C:\\", "Path=C:\\bin"}, NeverPrompt, nil, "s")
	for _, gone := range []string{"GOPASS_DEBUG_LOG_SECRETS", "GOPASS_CONFIG_KEY_0=x"} {
		for _, entry := range env {
			if strings.EqualFold(entry, gone) || strings.EqualFold(execpath.EnvName(entry), gone) {
				t.Errorf("%q kept", entry)
			}
		}
	}
	if got, _ := execpath.LookupEnv(env, "PATH"); got != `C:\bin` {
		t.Errorf("PATH = %q", got)
	}
	if !slices.Contains(env, `=C:=C:\`) {
		t.Error("drive entry dropped")
	}
}

func TestFindExecutableOnWindowsSkipsBatchFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	shims := t.TempDir()
	if err := os.WriteFile(filepath.Join(shims, "gopass.cmd"), []byte("@echo off\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"Path=" + shims + ";" + fakeBinDir, "PATHEXT=.CMD;.BAT;.EXE"}
	got, ok := execpath.Find(env, "gopass")
	if want := filepath.Join(fakeBinDir, "gopass.exe"); !ok || got != want {
		t.Fatalf("execpath.Find = %q, %v; want %q", got, ok, want)
	}
}

func TestFindExecutableOnUnixNeedsTheExecuteBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix only")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gopass"), []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + dir + ":" + fakeBinDir}
	got, ok := execpath.Find(env, "gopass")
	if want := filepath.Join(fakeBinDir, "gopass"); !ok || got != want {
		t.Fatalf("execpath.Find = %q, %v; want %q", got, ok, want)
	}
}

func TestSummarizeStderr(t *testing.T) {
	cases := map[string]string{
		"\x1b[1;31mError:\x1b[0m bad\r\nsecond": "Error: bad",
		"  \t \n":                               "",
		"line with KNOWN-VALUE inside":          "",
		strings.Repeat("é", 300):                strings.Repeat("é", maxDetailRunes) + "...",
	}
	for in, want := range cases {
		if got := summarizeStderr([]byte(in), []string{"", "KNOWN-VALUE"}); got != want {
			t.Errorf("summarizeStderr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCappedBuffer(t *testing.T) {
	b := &cappedBuffer{limit: 4}
	n, err := b.Write([]byte("abc"))
	n2, err2 := b.Write([]byte("def"))
	if n != 3 || n2 != 3 || err != nil || err2 != nil || string(b.data) != "abcd" || !b.overflow {
		t.Fatalf("buffer = %q overflow=%v (%d %d)", b.data, b.overflow, n, n2)
	}
}

func countName(env []string, name string) int {
	count := 0
	for _, entry := range env {
		if execpath.SameName(execpath.EnvName(entry), name) {
			count++
		}
	}
	return count
}
