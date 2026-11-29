package secrets

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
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

func TestSetupCommandRefusesRiskyCloneURLs(t *testing.T) {
	f := newFake(t)
	risky := []string{
		"   ",                          // only spaces
		"\u00a0\u3000",                 // only Unicode spaces
		" --upload-pack=x",             // a dash behind a space
		"\t-u=x",                       // a dash behind a tab
		"https://h/x ",                 // trailing space
		" https://h/x",                 // leading space
		"https://h/x\u00a0",            // trailing no-break space
		"https://h/a b.git",            // embedded space in a URL
		"git@h:a b.git",                // embedded space, scp form
		"https://h/a\u2028b",           // line separator
		"https://h/a\u2029b",           // paragraph separator
		"https://h/a\u3000b",           // ideographic space
		"ext::sh -c touch% /tmp/pwned", // git remote helper
		"ext::sh",                      // remote helper without spaces
		"fd::17",                       // fd remote helper
		"FD::17/x",                     // any case
		"my-helper.v2+x::addr",         // any helper name
		"-",                            // a lone dash
	}
	if runtime.GOOS == "windows" {
		risky = append(risky, `C:\Users\me\my store`+"\u2028")
	} else {
		risky = append(risky, "/home/me/my\u00a0store")
	}
	for _, url := range risky {
		cmd, err := SetupCommand(context.Background(), url, Options{Env: f.env()})
		if cmd != nil || !errors.Is(err, ErrCloneURL) {
			t.Errorf("SetupCommand(%q) = %v, %v; want ErrCloneURL", url, cmd, err)
			continue
		}
		if trimmed := strings.TrimSpace(url); len(trimmed) > 3 && strings.Contains(err.Error(), trimmed) {
			t.Errorf("error %q repeats the URL", err)
		}
	}
	if len(f.calls()) != 0 {
		t.Fatal("gopass ran")
	}
}

func TestSetupCommandAcceptsNormalCloneURLs(t *testing.T) {
	f := newFake(t)
	normal := []string{
		"https://user:tok@git.example.invalid/me/store.git",
		"ssh://git@git.example.invalid:2222/me/store.git",
		"git@git.example.invalid:me/store.git",
		"ssh://git@[::1]/me/store.git",
		"git@[::1]:me/store.git",
		"file:///srv/git/store.git",
		"../stores/pass",
		"./pass",
	}
	if runtime.GOOS == "windows" {
		// Local paths with spaces are common on Windows: plain spaces are
		// allowed in absolute and ./ or ../ paths only.
		normal = append(normal, `C:\srv\store.git`, `C:\Users\Me\My Stores\pass`, `\\server\share\my store`, `.\my store`)
	} else {
		normal = append(normal, "/srv/git/store.git", "/home/me/My Stores/pass", "./my store", "../my store")
	}
	for _, url := range normal {
		cmd, err := SetupCommand(context.Background(), url, Options{Env: f.env()})
		if err != nil || !slices.Equal(cmd.Args[1:], []string{"clone", url}) {
			t.Errorf("SetupCommand(%q) = %v, %v; want gopass clone with it", url, cmd, err)
		}
	}
}
