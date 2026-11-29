package install

import (
	"testing"

	"golang.org/x/sys/windows"
)

func isElevatedProcess() bool { return windows.GetCurrentProcessToken().IsElevated() }

// makeRemovable lets an unelevated test remove the admin-only folder it
// made (its owner may always change the access list); an elevated
// installer's envmgr is an administrator and needs no such step.
func makeRemovable(t *testing.T, dir string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// checkAdminOnly: the folder's access list is protected and grants only
// SYSTEM and Administrators. It is read with READ_CONTROL only (which the
// owner always has), so the check works from an unelevated test too.
func checkAdminOnly(t *testing.T, dir string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("reading the access list of %s: %v", dir, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Error("the access list inherits from the folder above")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("no access list: %v", err)
	}
	if dacl.AceCount != 2 {
		t.Errorf("%d access entries", dacl.AceCount)
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafePointer(&ace.SidStart)).String()
		if sid != "S-1-5-18" && sid != "S-1-5-32-544" {
			t.Errorf("an entry for %s", sid)
		}
	}
}
