package install

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// The system folders come from the system, not from the environment the
// person's programs can set.
func TestSystemWinDirsIgnoreTheEnvironment(t *testing.T) {
	t.Setenv("SystemRoot", `C:\Users\evil\fakewin`)
	t.Setenv("windir", `C:\Users\evil\fakewin`)
	t.Setenv("ProgramFiles", `C:\Users\evil\pf`)
	t.Setenv("SystemDrive", `Z:`)
	d, err := systemWinDirs()
	if err != nil {
		t.Fatal(err)
	}
	want, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if d.SystemRoot != want || strings.Contains(strings.ToLower(d.SystemRoot+d.ProgramFiles+d.ProgramFilesX86), "evil") {
		t.Errorf("%+v", d)
	}
	if err := d.check(); err != nil {
		t.Error(err)
	}
	if _, err := chocoEnv(d, `C:\Windows\Temp\x`); err != nil {
		t.Error(err)
	}
}
