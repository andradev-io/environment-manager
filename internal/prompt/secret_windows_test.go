package prompt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// fakeMinttyPty returns the reading end of a named pipe with the name Cygwin
// and MSYS give a pty (stdin in mintty and Git Bash), holding line.
func fakeMinttyPty(t *testing.T, line string) *os.File {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\msys-%016x-pty1-from-master`, time.Now().UnixNano())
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
	if !IsCygwinTerminal(f) {
		t.Skip("the fake pty pipe is not seen as a Cygwin terminal here")
	}
	return f
}

// Fix 8: a mintty / Git Bash pty is a terminal for line input, but echo
// cannot be turned off there. ReadSecret refuses before printing or reading
// anything and names Windows Terminal.
func TestSecretRefusesMinttyPty(t *testing.T) {
	f := fakeMinttyPty(t, "visible-key\n")
	if !IsTerminal(f) {
		t.Fatal("a mintty pty is a terminal for line input")
	}
	var out bytes.Buffer
	sr := NewSecretReader(NewReader(f), &out)
	v, err := sr.ReadSecret(context.Background(), "API key")
	if !errors.Is(err, ErrCannotHide) || v != "" || !strings.Contains(err.Error(), "Windows Terminal") {
		t.Fatalf("%q %v", v, err)
	}
	if out.Len() != 0 {
		t.Fatalf("printed %q", out.String())
	}
	// Nothing was read: the line is still there.
	if l, err := NewReader(f).ReadLine(context.Background()); l != "visible-key" || err != nil {
		t.Fatalf("line consumed: %q %v", l, err)
	}
}
