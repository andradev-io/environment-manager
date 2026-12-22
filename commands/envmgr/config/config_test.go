package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"
)

const testServer = "https://config.example.com"

// The test binary doubles as `envmgr config login billing/dev` run on the
// real stdin and stderr (a pty in the Linux tests), with the in-memory key
// store: never the real OS credential store.
func TestMain(m *testing.M) {
	if os.Getenv("ENVMGR_CONFIG_TEST_CHILD") == "1" {
		keyring.MockInit()
		root := &cobra.Command{Use: "envmgr"}
		CreateCommand(&context.EnvContext{}, root)
		root.SetArgs([]string{"config", "login", "billing/dev", "--server", testServer})
		os.Exit(exitcode.Report(os.Stderr, root.Execute()))
	}
	os.Exit(m.Run())
}

func execute(in io.Reader, args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetIn(in)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func mockKeys(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	t.Setenv("ENVMGR_HOME", t.TempDir()) // login records go there, never to the real home
	t.Setenv(configsrc.EnvAPIKey, "")
}

func storedKey(t *testing.T) (string, error) {
	t.Helper()
	k, _, err := configsrc.FindKey(testServer, "billing", "dev")
	return k, err
}

const savedLine = "envmgr: API key for " + testServer + " billing/dev saved in the OS credential store\n"

// Piped stdin (not a terminal): one line is read, trimmed, saved; nothing is
// prompted. This is the behaviour before hidden input moved to
// internal/prompt and must stay.
func TestLoginReadsOneLineWhenPiped(t *testing.T) {
	cases := map[string]string{
		"line":            "  k1  \nsecond line\n",
		"no newline":      "k1",
		"crlf":            "k1\r\n",
		"trailing spaces": "\tk1 \n",
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			mockKeys(t)
			out, errOut, err := execute(strings.NewReader(input), "config", "login", "billing/dev", "--server", testServer)
			if err != nil || out != "" || errOut != savedLine {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, out, errOut)
			}
			if k, err := storedKey(t); k != "k1" || err != nil {
				t.Fatalf("stored %q %v", k, err)
			}
		})
	}
}

// An *os.File that is not a terminal (a pipe) takes the same line path.
func TestLoginReadsOneLineFromAPipeFile(t *testing.T) {
	mockKeys(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	w.WriteString("k2\n")
	w.Close()
	_, errOut, err := execute(r, "config", "login", "billing/dev", "--server", testServer)
	if err != nil || errOut != savedLine {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if k, _ := storedKey(t); k != "k2" {
		t.Fatalf("stored %q", k)
	}
}

func TestLoginEmptyKeyIsRefused(t *testing.T) {
	for _, input := range []string{"", "\n", "   \n"} {
		mockKeys(t)
		_, errOut, err := execute(strings.NewReader(input), "config", "login", "billing/dev", "--server", testServer)
		if err == nil || err.Error() != "empty API key" || errOut != "" {
			t.Fatalf("%q: err=%v stderr=%q", input, err, errOut)
		}
		if _, err := storedKey(t); !errors.Is(err, configsrc.ErrNoKey) {
			t.Fatalf("%q: a key was stored (%v)", input, err)
		}
	}
}

// The limit of today's line read: at most 4096 bytes are read (a longer key
// is cut there). Kept as it was.
func TestLoginPipedReadLimit(t *testing.T) {
	mockKeys(t)
	long := strings.Repeat("k", 5000)
	if _, _, err := execute(strings.NewReader(long+"\n"), "config", "login", "billing/dev", "--server", testServer); err != nil {
		t.Fatal(err)
	}
	if k, _ := storedKey(t); k != long[:4096] {
		t.Fatalf("stored %d bytes", len(k))
	}
}

func TestLoginServerWideAndLogout(t *testing.T) {
	mockKeys(t)
	_, errOut, err := execute(strings.NewReader("wide\n"), "config", "login", "--server-wide", "--server", testServer)
	if err != nil || errOut != "envmgr: API key for "+testServer+" (all apps) saved in the OS credential store\n" {
		t.Fatalf("err=%v stderr=%q", err, errOut)
	}
	if k, _ := storedKey(t); k != "wide" {
		t.Fatalf("stored %q", k)
	}
	_, errOut, err = execute(strings.NewReader(""), "config", "logout", "--server-wide", "--server", testServer)
	if err != nil || errOut != "envmgr: API key for "+testServer+" (all apps) removed from the OS credential store\n" {
		t.Fatalf("logout err=%v stderr=%q", err, errOut)
	}
	if _, err := storedKey(t); !errors.Is(err, configsrc.ErrNoKey) {
		t.Fatalf("still stored: %v", err)
	}
}

func TestLoginHasNoKeyFlag(t *testing.T) {
	mockKeys(t)
	for _, flag := range []string{"--key", "--api-key", "--value"} {
		if _, _, err := execute(strings.NewReader("k\n"), "config", "login", "billing/dev", "--server", testServer, flag, "x"); err == nil {
			t.Fatalf("%s accepted", flag)
		}
	}
}
