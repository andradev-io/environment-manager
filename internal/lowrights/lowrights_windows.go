// Package lowrights starts a program with the user's normal rights from a
// process that runs as administrator (Windows).
//
// The agent uses it to keep administrator rights away from everything but the
// hosts file: git, the dotfiles links and the package queries work on files any
// program of the user can change, so running them as administrator would hand
// those programs administrator rights.
package lowrights

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// luaToken makes CreateRestrictedToken filter the token the way a sign-in of
// an administrator does: the administrator groups only deny, and the
// privileges a normal user does not have are gone.
const luaToken = 0x4

// mediumIntegrity is the integrity level of a normal program.
const mediumIntegrity = "S-1-16-8192"

// Available reports whether this process has administrator rights that Command
// can leave out: it runs elevated, as a person. The system's own accounts have
// no normal rights to fall back to, and their home is not the person's.
func Available() bool {
	token := windows.GetCurrentProcessToken()
	if !token.IsElevated() {
		return false
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return false
	}
	for _, kind := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinLocalServiceSid, windows.WinNetworkServiceSid} {
		if user.User.Sid.IsWellKnown(kind) {
			return false
		}
	}
	return true
}

// Command is exec.Command for a program that gets the user's normal rights.
// The caller calls done once the program was started (or did not start).
func Command(exe string, args ...string) (cmd *exec.Cmd, done func(), err error) {
	token, err := Token()
	if err != nil {
		return nil, nil, err
	}
	cmd = exec.Command(exe, args...)
	// With a token and no Env, Go takes the environment from the registry, and
	// what is set only in this terminal (a proxy, a PATH entry) would be lost.
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: token}
	return cmd, func() { _ = token.Close() }, nil
}

// Token returns the token of this process without its administrator rights, for
// exec.Cmd's SysProcAttr.Token. It is the same user, so the home folder, the
// files and the stored credentials are the same. The caller closes it.
//
// It is an error when the result would still have administrator rights: the
// caller must not start the program then.
func Token() (_ syscall.Token, err error) {
	var own windows.Token
	const access = windows.TOKEN_DUPLICATE | windows.TOKEN_QUERY | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_ADJUST_DEFAULT
	if err := windows.OpenProcessToken(windows.CurrentProcess(), access, &own); err != nil {
		return 0, fmt.Errorf("own token: %w", err)
	}
	defer own.Close()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	disable := windows.SIDAndAttributes{Sid: admins}
	var low windows.Token
	r, _, callErr := procCreateRestrictedToken.Call(uintptr(own), luaToken,
		1, uintptr(unsafe.Pointer(&disable)), 0, 0, 0, 0, uintptr(unsafe.Pointer(&low)))
	if r == 0 {
		return 0, fmt.Errorf("restricted token: %w", callErr)
	}
	defer func() {
		if err != nil {
			low.Close()
		}
	}()
	if err := lower(low); err != nil {
		return 0, err
	}
	if err := check(low); err != nil {
		return 0, err
	}
	return syscall.Token(low), nil
}

// lower gives token the integrity of a normal program and makes the user, not
// the administrators, the owner of what it creates.
func lower(token windows.Token) error {
	level, err := windows.StringToSid(mediumIntegrity)
	if err != nil {
		return err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: level, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		return fmt.Errorf("integrity level: %w", err)
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	owner := struct{ sid *windows.SID }{user.User.Sid}
	if err := windows.SetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner))); err != nil {
		return fmt.Errorf("owner: %w", err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	var entries []windows.EXPLICIT_ACCESS
	for _, sid := range []*windows.SID{user.User.Sid, system} {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	runtime.KeepAlive(user) // the entries hold their SIDs as plain numbers
	runtime.KeepAlive(system)
	if err != nil {
		return err
	}
	dacl := struct{ acl *windows.ACL }{acl}
	if err := windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&dacl)), uint32(unsafe.Sizeof(dacl))); err != nil {
		return fmt.Errorf("default access: %w", err)
	}
	return nil
}

// check refuses a token that still has administrator rights.
func check(token windows.Token) error {
	// Not token.IsElevated: it says no when the question fails.
	var elevated, size uint32
	if err := windows.GetTokenInformation(token, windows.TokenElevation, (*byte)(unsafe.Pointer(&elevated)), uint32(unsafe.Sizeof(elevated)), &size); err != nil {
		return fmt.Errorf("elevation: %w", err)
	}
	if elevated != 0 {
		return errors.New("the restricted token is still elevated")
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return err
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.Equals(admins) && g.Attributes&windows.SE_GROUP_ENABLED != 0 {
			return errors.New("the restricted token still counts as an administrator")
		}
	}
	return nil
}
