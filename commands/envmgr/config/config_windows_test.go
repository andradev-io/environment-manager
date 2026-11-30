package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"golang.org/x/sys/windows"
)

// fakeMinttyStdin returns the reading end of a named pipe whose name is the
// one Cygwin and MSYS give a pty (what stdin is in mintty and Git Bash), with
// line already written to it.
func fakeMinttyStdin(t *testing.T, line string) *os.File {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\msys-%016x-pty0-from-master`, time.Now().UnixNano())
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := windows.CreateNamedPipe(n, windows.PIPE_ACCESS_OUTBOUND, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Skipf("CreateNamedPipe: %v", err)
	}
	t.Cleanup(func() { windows.CloseHandle(srv) })
	cli, err := windows.CreateFile(n, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Skipf("open pipe: %v", err)
	}
	f := os.NewFile(uintptr(cli), "stdin")
	t.Cleanup(func() { f.Close() })
	var written uint32
	if err := windows.WriteFile(srv, []byte(line), &written, nil); err != nil {
		t.Fatal(err)
	}
	if !prompt.IsCygwinTerminal(f) {
		t.Skip("the fake pty pipe is not seen as a Cygwin terminal here")
	}
	return f
}

// Fix 8 (plan 3.4): in mintty / Git Bash stdin is a Cygwin pty, which the
// console API cannot hide. Before, login read a plain line there (with
// echo) and saved it. Now it refuses, reads nothing, saves nothing, and
// names the alternatives.
func TestLoginRefusesOnMinttyPty(t *testing.T) {
	mockKeys(t)
	in := fakeMinttyStdin(t, "s3cret-typed-visibly\n")
	out, errOut, err := execute(in, "config", "login", "billing/dev", "--server", testServer)
	if err == nil {
		t.Fatalf("accepted a key on a mintty pty (stderr %q)", errOut)
	}
	msg := err.Error()
	for _, want := range []string{"cannot hide", "Windows Terminal", "$" + configsrc.EnvAPIKey} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if strings.Contains(out+errOut+msg, "s3cret") {
		t.Fatalf("the key was echoed: stdout %q stderr %q err %q", out, errOut, msg)
	}
	if _, err := storedKey(t); !errors.Is(err, configsrc.ErrNoKey) {
		t.Fatalf("a key was stored (%v)", err)
	}
}
