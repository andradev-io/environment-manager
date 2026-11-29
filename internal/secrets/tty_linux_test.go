package secrets

import (
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/andradev-io/environment-manager/internal/execpath"
)

// openPTY opens a pseudo-terminal pair through /dev/ptmx, without cgo.
func openPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("unlockpt: %v", err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("ptsname: %v", err)
	}
	name := "/dev/pts/" + strconv.Itoa(n)
	slave, err := os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open %s: %v", name, err)
	}
	t.Cleanup(func() { slave.Close() })
	return slave, name
}

func TestTerminalNameFindsThePTY(t *testing.T) {
	slave, name := openPTY(t)
	got, ok := terminalName(slave)
	if !ok || got != name {
		t.Fatalf("terminalName = %q, %v; want %q", got, ok, name)
	}
}

func TestInteractiveEnvSetsGPGTTYOnlyWhenUnset(t *testing.T) {
	slave, name := openPTY(t)
	env := childEnv([]string{"GPG_TTY="}, Interactive, slave, "s")
	if got, _ := execpath.LookupEnv(env, "GPG_TTY"); got != name || countName(env, "GPG_TTY") != 1 {
		t.Fatalf("GPG_TTY = %q, want %q once", got, name)
	}
	env = childEnv([]string{"GPG_TTY=/dev/pts/999"}, Interactive, slave, "s")
	if got, _ := execpath.LookupEnv(env, "GPG_TTY"); got != "/dev/pts/999" {
		t.Fatalf("GPG_TTY = %q, want the user's", got)
	}
}

func TestTerminalNameOfANonTerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if name, ok := terminalName(f); ok {
		t.Fatalf("terminalName(/dev/null) = %q", name)
	}
}
