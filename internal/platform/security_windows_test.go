//go:build windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// These tests read real security descriptors. They set access lists only on
// files and folders inside their own temporary folders.

func currentUserSID(t *testing.T) *windows.SID {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid, err := u.User.Sid.Copy()
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func wellKnown(t *testing.T, s string) *windows.SID {
	t.Helper()
	sid, err := windows.StringToSid(s)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

type grant struct {
	sid         *windows.SID
	mask        windows.ACCESS_MASK
	inheritance uint32
}

// setDACL gives path (inside a temporary folder) a protected DACL with
// exactly grants, plus full control for the current user so the test can
// clean up.
func setDACL(t *testing.T, root, path string, grants ...grant) {
	t.Helper()
	if !strings.HasPrefix(path, root+string(filepath.Separator)) {
		t.Fatalf("refusing to change the access list of %s", path)
	}
	me := currentUserSID(t)
	grants = append(grants, grant{me, windows.GENERIC_ALL, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT})
	var entries []windows.EXPLICIT_ACCESS
	for _, g := range grants {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: g.mask,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       g.inheritance,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(g.sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func findACE(s FileSecurity, sid string) (ACE, bool) {
	for _, a := range s.ACEs {
		if a.SID == sid {
			return a, true
		}
	}
	return ACE{}, false
}

func TestReadFileSecurityOfTempFiles(t *testing.T) {
	dir := t.TempDir()
	me := currentUserSID(t).String()
	users := wellKnown(t, sidUsers)

	file := filepath.Join(dir, "choco.exe")
	if err := os.WriteFile(file, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	setDACL(t, dir, file, grant{users, windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE, windows.NO_INHERITANCE})
	// An elevated process creates files owned by Administrators (as on CI);
	// this test needs one owned by the user.
	if err := windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION, currentUserSID(t), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	s, err := readFileSecurity(file)
	if err != nil {
		t.Fatal(err)
	}
	if s.Dir || s.Reparse || s.NullDACL || s.Owner != me {
		t.Fatalf("file: %+v (owner want %s)", s, me)
	}
	if a, ok := findACE(s, sidUsers); !ok || a.Type != AceAllowed || a.Mask&^safeOnObject != 0 || a.Mask&rightReadData == 0 {
		t.Fatalf("Users entry: %+v", s.ACEs)
	}
	// The owner is this user, not an administrator group: refused, by name.
	if p := judgeObject(file, roleFile, s); !strings.Contains(p, "owned by the account "+me) {
		t.Errorf("judge: %q", p)
	}
	// As if an administrator owned it, the same access list is trusted
	// except for this user's own full control.
	s.Owner = sidAdministrators
	if p := judgeObject(file, roleFile, s); !strings.Contains(p, me+" may change") {
		t.Errorf("judge with a trusted owner: %q", p)
	}

	// A folder with an inherit-only entry that would let Users write files
	// created later.
	sub := filepath.Join(dir, "bin")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	setDACL(t, dir, sub,
		grant{users, windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT},
		grant{users, windows.FILE_WRITE_DATA, windows.INHERIT_ONLY_ACE | windows.OBJECT_INHERIT_ACE})
	s, err = readFileSecurity(sub)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Dir || s.Reparse || s.NullDACL {
		t.Fatalf("folder: %+v", s)
	}
	io := false
	for _, a := range s.ACEs {
		if a.SID == sidUsers && a.Flags&AceInheritOnly != 0 && a.Flags&AceObjectInherit != 0 && a.Mask&rightWriteData != 0 {
			io = true
		}
	}
	if !io {
		t.Fatalf("inherit-only entry not read: %+v", s.ACEs)
	}
	s.Owner = sidAdministrators
	s.ACEs = withoutSID(s.ACEs, me)
	if p := judgeObject(sub, roleFolder, s); !strings.Contains(p, `BUILTIN\Users would be able to change files created later`) {
		t.Errorf("judge folder: %q", p)
	}

	// A NULL DACL.
	null := filepath.Join(dir, "null")
	if err := os.WriteFile(null, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(null, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if s, err := readFileSecurity(null); err != nil || !s.NullDACL {
		t.Fatalf("NULL DACL: %+v, %v", s, err)
	}

	// A symbolic link is read itself, never followed (needs Developer Mode
	// or the symlink privilege).
	lnk := filepath.Join(dir, "lnk")
	if err := os.Symlink(file, lnk); err != nil {
		t.Logf("symbolic link not tested: %v", err)
	} else if s, err := readFileSecurity(lnk); err != nil || !s.Reparse {
		t.Fatalf("link: %+v, %v", s, err)
	}

	// A junction (any user may make one, which is how a standard user would
	// point C:\ProgramData\chocolatey at their own folder) is read itself.
	junction := filepath.Join(dir, "junction")
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", junction, sub)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Logf("junction not tested: %v %s", err, out)
	} else {
		s, err := readFileSecurity(junction)
		if err != nil || !s.Reparse || !s.Dir {
			t.Fatalf("junction: %+v, %v", s, err)
		}
		s.Owner = sidAdministrators
		if p := judgeObject(junction, roleFolder, s); !strings.Contains(p, "link or reparse point") {
			t.Errorf("judge junction: %q", p)
		}
	}

	if _, err := readFileSecurity(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing file read")
	}
}

func withoutSID(aces []ACE, sid string) []ACE {
	var out []ACE
	for _, a := range aces {
		if a.SID != sid {
			out = append(out, a)
		}
	}
	return out
}

// HostDrive on this machine: the system drive is a local fixed volume,
// defined the same way system-wide.
func TestHostDriveSystemDrive(t *testing.T) {
	sysDrive := os.Getenv("SystemDrive")
	if len(sysDrive) != 2 {
		t.Skipf("SystemDrive is %q", sysDrive)
	}
	info, err := HostDrive(sysDrive[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %+v", sysDrive, info)
	if info.Type != DriveFixed || !strings.HasPrefix(strings.ToLower(info.Device), localVolume) || !strings.EqualFold(info.Global, info.Device) {
		t.Fatalf("%+v", info)
	}
	if err := CheckDrive(sysDrive[0], info, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := HostDrive('1'); err == nil {
		t.Fatal("drive 1: accepted")
	}
}

// CheckChoco on this machine reads choco's real folder (read-only) when it
// exists, and reports what it decided.
func TestCheckChocoOnThisMachine(t *testing.T) {
	if _, err := os.Lstat(chocoPath); err != nil {
		t.Skipf("no choco here: %v", err)
	}
	t.Logf("CheckChoco: %v", CheckChoco(OSProbe()))
	for _, o := range chocoChain {
		s, err := OSProbe().(SecurityProbe).FileSecurity(o.path)
		t.Logf("%s: %+v %v", o.path, s, err)
	}
}
