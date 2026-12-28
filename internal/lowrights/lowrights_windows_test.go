package lowrights

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// report is what the child started with Command finds out about itself.
type report struct {
	Input      string
	Elevated   bool
	HostsWrite bool   // it could open the hosts file for writing (it writes nothing)
	HomeWrite  string // error of writing a file of the user's
	Owner      string // owner of that file
	User       string
	Git        string // error of running git, "" when it ran or is missing
	Symlink    string // error of making a link (Developer Mode decides)
}

func TestMain(m *testing.M) {
	if dir := os.Getenv("LOWRIGHTS_TEST_CHILD"); dir != "" {
		childReport(dir)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func text(err error) string {
	if err != nil {
		return err.Error()
	}
	return ""
}

func hostsFile() string {
	sys, _ := windows.GetSystemDirectory()
	return filepath.Join(sys, "drivers", "etc", "hosts")
}

// writable opens the file for writing and closes it: nothing is written.
func writable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	return f.Close() == nil
}

func childReport(dir string) {
	in, _ := io.ReadAll(os.Stdin)
	r := report{Input: string(in), Elevated: windows.GetCurrentProcessToken().IsElevated(), HostsWrite: writable(hostsFile())}
	path := filepath.Join(dir, "made-by-child")
	r.HomeWrite = text(os.WriteFile(path, []byte("x"), 0o600))
	if sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION); err == nil {
		if o, _, err := sd.Owner(); err == nil {
			r.Owner = o.String()
		}
	}
	if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
		r.User = u.User.Sid.String()
	}
	if git, err := exec.LookPath("git"); err == nil {
		r.Git = text(exec.Command(git, "--version").Run())
	}
	r.Symlink = text(os.Symlink(path, filepath.Join(dir, "link")))
	_ = json.NewEncoder(os.Stdout).Encode(r)
}

// A program started with Command has the user's files but no administrator
// rights. Run from an administrator terminal (CI does) this proves the drop;
// without one it only proves that such a program starts and works.
func TestTokenDropsAdministratorRights(t *testing.T) {
	admin := windows.GetCurrentProcessToken().IsElevated()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, flags := range map[string]uint32{"same console": 0, "no window": windows.CREATE_NO_WINDOW} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			// Set only in this process, not in the registry: the program must
			// see it, or it would run the tests.
			t.Setenv("LOWRIGHTS_TEST_CHILD", dir)
			cmd, done, err := Command(exe)
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			cmd.Stdin = strings.NewReader("hello")
			cmd.SysProcAttr.CreationFlags = flags
			out, err := cmd.Output()
			if err != nil {
				var ee *exec.ExitError
				errors.As(err, &ee)
				t.Fatalf("the program did not run: %v %+v", err, ee)
			}
			var r report
			if err := json.Unmarshal(out, &r); err != nil {
				t.Fatalf("%v in %q", err, out)
			}
			t.Logf("this process: administrator %v, hosts file writable %v; the program: %+v", admin, writable(hostsFile()), r)
			if r.Elevated || r.HostsWrite {
				t.Error("the program still has administrator rights")
			}
			if r.Input != "hello" || r.HomeWrite != "" || r.Git != "" {
				t.Error("the program cannot work with the user's files")
			}
			if r.Owner != r.User {
				t.Errorf("its files belong to %s, not to the user", r.Owner)
			}
			_ = os.Remove(filepath.Join(dir, "link"))
			_ = os.Remove(filepath.Join(dir, "made-by-child"))
		})
	}
}
