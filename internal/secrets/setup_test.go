package secrets

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSetupCommandArgvAndEnvironment(t *testing.T) {
	cases := []struct {
		name     string
		cloneURL string
		args     []string
	}{
		{"setup", "", []string{"setup"}},
		{"clone", "git@example.invalid:me/store.git", []string{"clone", "git@example.invalid:me/store.git"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, fakeRule{Args: tc.args})
			env := f.env(
				"GOPASS_DEBUG_LOG=/tmp/log", "GOPASS_DEBUG=1", "GOPASS_DEBUG_LOG_SECRETS=true", "GOPASS_CPU_PROFILE=/tmp/cpu", "GOPASS_MEM_PROFILE=/tmp/mem",
				"GOPASS_CONFIG_COUNT=1", "GOPASS_CONFIG_KEY_0=core.autosync", "GOPASS_CONFIG_VALUE_0=true",
				"GOPASS_HOMEDIR=/home/me", "GOPASS_GPG_OPTS=--user-opt",
			)
			envBefore := slices.Clone(env)

			cmd, err := SetupCommand(context.Background(), tc.cloneURL, Options{Env: env, Mode: NeverPrompt})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(env, envBefore) {
				t.Fatal("SetupCommand changed its input environment")
			}
			if cmd.Path != filepath.Join(fakeBinDir, "gopass"+exeSuffix()) || !slices.Equal(cmd.Args[1:], tc.args) {
				t.Fatalf("command = %q %q", cmd.Path, cmd.Args)
			}
			if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil {
				t.Fatal("SetupCommand must leave the terminal to the caller")
			}
			if err := cmd.Run(); err != nil {
				t.Fatalf("running the fake: %v", err)
			}
			calls := f.calls()
			if len(calls) != 1 || !slices.Equal(calls[0].Args, tc.args) {
				t.Fatalf("calls = %q", argsOf(calls))
			}
			got := calls[0].Env
			for _, dropped := range []string{"GOPASS_DEBUG_LOG", "GOPASS_DEBUG", "GOPASS_DEBUG_LOG_SECRETS", "GOPASS_CPU_PROFILE", "GOPASS_MEM_PROFILE"} {
				if _, ok := lookupLogged(got, dropped); ok {
					t.Errorf("%s reached gopass setup", dropped)
				}
			}
			for name, want := range map[string]string{"GOPASS_CONFIG_COUNT": "1", "GOPASS_CONFIG_KEY_0": "core.autosync", "GOPASS_CONFIG_VALUE_0": "true", "GOPASS_HOMEDIR": "/home/me", "GOPASS_GPG_OPTS": "--user-opt"} {
				if v, _ := lookupLogged(got, name); v != want {
					t.Errorf("%s = %q, want the user's %q (setup keeps the user's settings)", name, v, want)
				}
			}
			for _, added := range []string{"GOPASS_AGE_PASSWORD", "GOPASS_NO_NOTIFY", "GOPASS_CONFIG_KEY_1"} {
				if _, ok := lookupLogged(got, added); ok {
					t.Errorf("%s was added to gopass setup", added)
				}
			}
		})
	}
}

func TestSetupCommandRefusesBadCloneURLsWithoutRepeatingThem(t *testing.T) {
	f := newFake(t)
	for _, url := range []string{" ", "\t", "-u=SECRET-TOKEN", "--upload-pack=x", "https://SECRET-TOKEN@h/x\n", "https://h/\x1b[2Jx", "https://h/​x"} {
		cmd, err := SetupCommand(context.Background(), url, Options{Env: f.env()})
		if cmd != nil || !errors.Is(err, ErrCloneURL) {
			t.Fatalf("SetupCommand(%q) = %v, %v; want ErrCloneURL", url, cmd, err)
		}
		if strings.Contains(err.Error(), "SECRET-TOKEN") || strings.TrimSpace(url) != "" && strings.Contains(err.Error(), url) {
			t.Fatalf("error %q repeats the URL", err)
		}
	}
	if len(f.calls()) != 0 {
		t.Fatal("gopass ran")
	}
}

func TestSetupCommandWithoutGopass(t *testing.T) {
	for _, env := range [][]string{nil, {"PATH=" + t.TempDir()}, {"PATH=relative" + string(filepath.ListSeparator) + "."}} {
		if _, err := SetupCommand(context.Background(), "", Options{Env: env}); !errors.Is(err, ErrNotInstalled) {
			t.Fatalf("SetupCommand with %q = %v, want ErrNotInstalled", env, err)
		}
	}
}
