package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// Optional parts of a Probe. DetectManagers and CheckChoco use them when the
// Probe has them; without one, what it would check is refused (never
// assumed safe). OSProbe has all three.

// LinkProbe reads symbolic links without following them. In WSL every path
// is resolved link by link through it before it is looked at.
type LinkProbe interface {
	Lstat(path string) (fs.FileInfo, error) // does not follow a final link
	Readlink(path string) (string, error)
}

// DriveProbe describes a Windows drive letter without opening any file on
// the drive.
type DriveProbe interface {
	Drive(letter byte) (DriveInfo, error)
}

// SecurityProbe reads the owner and access list of a Windows file or folder.
type SecurityProbe interface {
	// FileSecurity describes the object at path itself: a link, junction or
	// other reparse point is never followed.
	FileSecurity(path string) (FileSecurity, error)
}

// DriveType is GetDriveType's answer (the same values).
type DriveType uint32

const (
	DriveUnknown   DriveType = 0
	DriveNoRootDir DriveType = 1
	DriveRemovable DriveType = 2
	DriveFixed     DriveType = 3
	DriveRemote    DriveType = 4
	DriveCDROM     DriveType = 5
	DriveRAMDisk   DriveType = 6
)

// DriveInfo is a Windows drive letter as the system reports it.
type DriveInfo struct {
	// Device is the target of the letter's DOS device name as this process
	// sees it (QueryDosDevice): \Device\HarddiskVolume3 for a local volume,
	// \Device\LanmanRedirector\;Z:...\server\share for a mapped share,
	// \??\C:\folder for a subst drive.
	Device string
	// Global is the system-wide definition of the letter (\GLOBAL??), ""
	// when there is none or it could not be read. It differs from Device
	// when the letter is redefined in this logon session.
	Global string
	// Type is what GetDriveType reports. HostDrive sets DriveRemote without
	// asking when Device already names a network redirector, or a subst
	// drive leads to one.
	Type DriveType
}

// Remote reports a drive the system reports as remote, or whose device is
// a known network redirector or a UNC path (subst of \\server\share).
func (d DriveInfo) Remote() bool { return d.Type == DriveRemote || remoteDevice(d.Device) }

// networkDevices are the device names of the network redirectors Windows
// ships (SMB, the MUP, WebDAV, RDP client drives, NFS, the WSL 9P share)
// and VirtualBox shared folders.
var networkDevices = []string{
	`\device\lanmanredirector`, `\device\mup`, `\device\webdavredirector`,
	`\device\rdpdr`, `\device\nfsrdr`, `\device\p9rdr`, `\device\vboxminirdr`,
}

func remoteDevice(dev string) bool {
	d := strings.ToLower(dev)
	if strings.HasPrefix(d, `\??\unc\`) || strings.HasPrefix(d, `\\`) {
		return true
	}
	for _, n := range networkDevices {
		if d == n || strings.HasPrefix(d, n+`\`) || strings.HasPrefix(d, n+`;`) {
			return true
		}
	}
	return false
}

// substDrive returns the drive letter a subst drive's device leads to
// (\??\C:\folder gives 'C').
func substDrive(dev string) (byte, bool) {
	rest, ok := strings.CutPrefix(dev, `\??\`)
	if !ok || len(rest) < 2 || !isLetter(rest[0]) || rest[1] != ':' {
		return 0, false
	}
	return upper(rest[0]), true
}

func upper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 'a' + 'A'
	}
	return c
}

// ErrDriveRefused is matched by the errors of CheckDrive.
var ErrDriveRefused = errors.New("envmgr does not look at this drive")

// CheckDrive judges a drive for detection and presence: nil when files on it
// may be looked at. A drive the system reports as remote (or a network
// redirector), one that does not exist or whose type is unknown, and any
// error reading it are refused. info and err are what HostDrive (or a
// DriveProbe) returned for letter.
func CheckDrive(letter byte, info DriveInfo, err error) error {
	letter = upper(letter)
	switch {
	case err != nil:
		return fmt.Errorf("%w: cannot tell whether %c: is a network drive: %v", ErrDriveRefused, letter, err)
	case info.Remote():
		return fmt.Errorf("%w: %c: is a network drive (%s)", ErrDriveRefused, letter, shown(info.Device))
	case info.Type == DriveNoRootDir:
		return fmt.Errorf("%w: there is no drive %c:", ErrDriveRefused, letter)
	case info.Type == DriveUnknown:
		return fmt.Errorf("%w: the type of drive %c: is unknown", ErrDriveRefused, letter)
	}
	return nil
}

// drives caches CheckDrive per letter for one detection. A Probe without
// DriveProbe refuses every drive.
type drives struct {
	probe Probe
	seen  map[byte]error
}

func newDrives(p Probe) *drives { return &drives{probe: p, seen: map[byte]error{}} }

func (d *drives) info(letter byte) (DriveInfo, error) {
	dp, ok := d.probe.(DriveProbe)
	if !ok {
		return DriveInfo{}, errors.New("the probe cannot read drive types")
	}
	return dp.Drive(upper(letter))
}

// check is CheckDrive for the drive of a plain drive-letter path.
func (d *drives) check(p string) error {
	if len(p) < 2 || !isLetter(p[0]) || p[1] != ':' {
		return fmt.Errorf("%w: %s has no drive letter", ErrDriveRefused, shown(p))
	}
	l := upper(p[0])
	if err, ok := d.seen[l]; ok {
		return err
	}
	info, err := d.info(l)
	err = CheckDrive(l, info, err)
	d.seen[l] = err
	return err
}

// FileSecurity is the owner and access list of one Windows file or folder,
// as a SecurityProbe read them (from one open handle that does not follow
// links).
type FileSecurity struct {
	Dir     bool // a folder
	Reparse bool // a reparse point: symbolic link, junction, mount point, app execution alias or any other
	// Owner is the owner's SID ("S-1-5-32-544"); "" when the descriptor
	// names none.
	Owner string
	// NullDACL: the object has no access list (absent or NULL), so everyone
	// has full access.
	NullDACL bool
	ACEs     []ACE // the DACL in order
}

// ACE is one entry of a DACL.
type ACE struct {
	Type  uint8  // ACE_HEADER.AceType
	Flags uint8  // ACE_HEADER.AceFlags
	Mask  uint32 // the access mask
	// SID is the principal for ACCESS_ALLOWED_ACE_TYPE and
	// ACCESS_DENIED_ACE_TYPE entries; "" for other types (not parsed).
	SID string
}

// ACE types and flags (winnt.h).
const (
	AceAllowed              uint8 = 0x0
	AceDenied               uint8 = 0x1
	aceDeniedObject         uint8 = 0x6
	aceDeniedCallback       uint8 = 0xA
	aceDeniedCallbackObject uint8 = 0xC

	AceObjectInherit    uint8 = 0x1
	AceContainerInherit uint8 = 0x2
	AceNoPropagate      uint8 = 0x4
	AceInheritOnly      uint8 = 0x8
	AceInherited        uint8 = 0x10
)

// File access rights (winnt.h).
const (
	rightReadData       uint32 = 0x1
	rightWriteData      uint32 = 0x2 // folder: add a file
	rightAppendData     uint32 = 0x4 // folder: add a subfolder
	rightReadEA         uint32 = 0x8
	rightWriteEA        uint32 = 0x10
	rightExecute        uint32 = 0x20
	rightDeleteChild    uint32 = 0x40
	rightReadAttributes uint32 = 0x80
	rightWriteAttribute uint32 = 0x100
	rightDelete         uint32 = 0x10000
	rightReadControl    uint32 = 0x20000
	rightWriteDAC       uint32 = 0x40000
	rightWriteOwner     uint32 = 0x80000
	rightSynchronize    uint32 = 0x100000
	rightSystemSecurity uint32 = 0x1000000
	rightMaximumAllowed uint32 = 0x2000000
	rightGenericAll     uint32 = 0x10000000
	rightGenericExecute uint32 = 0x20000000
	rightGenericWrite   uint32 = 0x40000000
	rightGenericRead    uint32 = 0x80000000

	// safeOnObject: reading and running. Every other bit, unknown bits
	// included, lets the holder change the object or its contents.
	safeOnObject = rightReadData | rightReadEA | rightExecute | rightReadAttributes |
		rightReadControl | rightSynchronize | rightGenericRead | rightGenericExecute
	// safeOnAncestor: a folder above choco's may let others add entries and
	// write its attributes (C:\ProgramData lets Users create folders), but
	// not delete or rename it or its entries, nor change its permissions or
	// owner. (Writing attributes cannot turn a folder that is not empty
	// into a reparse point.)
	safeOnAncestor = safeOnObject | rightWriteData | rightAppendData | rightWriteEA |
		rightWriteAttribute | rightGenericWrite
)

var rightNames = []struct {
	bit  uint32
	name string
}{
	{rightWriteData, "write data or add files"},
	{rightAppendData, "append data or add folders"},
	{rightWriteEA, "write extended attributes"},
	{rightDeleteChild, "delete entries"},
	{rightWriteAttribute, "write attributes"},
	{rightDelete, "delete or rename"},
	{rightWriteDAC, "change permissions"},
	{rightWriteOwner, "take ownership"},
	{rightSystemSecurity, "change auditing"},
	{rightMaximumAllowed, "maximum allowed"},
	{rightGenericAll, "full control"},
	{rightGenericWrite, "write"},
}

func rightsText(mask uint32) string {
	var parts []string
	for _, r := range rightNames {
		if mask&r.bit != 0 {
			parts = append(parts, r.name)
			mask &^= r.bit
		}
	}
	if mask != 0 {
		parts = append(parts, fmt.Sprintf("unknown rights 0x%x", mask))
	}
	return strings.Join(parts, ", ")
}

// Well-known SIDs.
const (
	sidAdministrators  = "S-1-5-32-544"
	sidSystem          = "S-1-5-18"
	sidTrustedInstall  = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	sidCreatorOwner    = "S-1-3-0"
	sidOwnerRights     = "S-1-3-4"
	sidUsers           = "S-1-5-32-545"
	sidAuthenticated   = "S-1-5-11"
	sidEveryone        = "S-1-1-0"
	sidInteractive     = "S-1-5-4"
	sidCreatorGroup    = "S-1-3-1"
	sidAllAppPackages  = "S-1-15-2-1"
	sidGuests          = "S-1-5-32-546"
	sidPowerUsers      = "S-1-5-32-547"
	sidAnonymous       = "S-1-5-7"
	sidLocalService    = "S-1-5-19"
	sidNetworkService  = "S-1-5-20"
	sidServiceLogon    = "S-1-5-6"
	sidRestrictedToken = "S-1-5-12"
)

// principalNames names the SIDs a message may show. Others are shown as
// their SID: envmgr never asks Windows for an account name (that lookup can
// contact a domain controller).
var principalNames = map[string]string{
	sidAdministrators: `BUILTIN\Administrators`, sidSystem: `NT AUTHORITY\SYSTEM`,
	sidTrustedInstall: `NT SERVICE\TrustedInstaller`, sidCreatorOwner: "CREATOR OWNER",
	sidOwnerRights: "OWNER RIGHTS", sidUsers: `BUILTIN\Users`, sidAuthenticated: `NT AUTHORITY\Authenticated Users`,
	sidEveryone: "Everyone", sidInteractive: `NT AUTHORITY\INTERACTIVE`, sidCreatorGroup: "CREATOR GROUP",
	sidAllAppPackages: "ALL APPLICATION PACKAGES", sidGuests: `BUILTIN\Guests`, sidPowerUsers: `BUILTIN\Power Users`,
	sidAnonymous: `NT AUTHORITY\ANONYMOUS LOGON`, sidLocalService: `NT AUTHORITY\LOCAL SERVICE`,
	sidNetworkService: `NT AUTHORITY\NETWORK SERVICE`, sidServiceLogon: `NT AUTHORITY\SERVICE`,
	sidRestrictedToken: `NT AUTHORITY\RESTRICTED`,
}

func principal(sid string) string {
	if sid == "" {
		return "an unnamed account"
	}
	if n, ok := principalNames[sid]; ok {
		return n
	}
	return "the account " + shown(sid)
}

// trustedOwner: the principals that may own choco's folders and program.
func trustedOwner(sid string) bool {
	return sid == sidAdministrators || sid == sidSystem || sid == sidTrustedInstall
}

// trustRole is where an object sits on choco's path.
type trustRole int

const (
	roleAncestor trustRole = iota // C:\ and C:\ProgramData
	roleFolder                    // C:\ProgramData\chocolatey and its bin
	roleFile                      // choco.exe
)

// judgeObject returns what is wrong with one object of choco's path, or "".
//
// The rules: not a reparse point; a folder or a file as expected; owned by
// Administrators, SYSTEM or TrustedInstaller (the owner may always change
// the permissions); an access list present; and no allow entry for any other
// principal grants a right outside the safe set of the role.
//
// Which entries count: an entry applies to the object itself unless it is
// inherit-only. On choco's two folders an inheritable entry (object or
// container inherit, inherit-only or not) also counts, since it would apply
// to files created there later (a choco upgrade writes a new choco.exe),
// except an inherit-only CREATOR OWNER entry: it becomes the creator of the
// new file, and only the trusted principals can create files there (which
// this same check verifies). On the ancestors only the entries that apply to
// the folder itself count: choco's folder has its own checked access list,
// so what an ancestor would give to new children does not matter.
//
// OWNER RIGHTS (S-1-3-4) applies to the owner, which is already checked.
// Deny entries are skipped: they can only take access away, so skipping them
// can only make the check stricter. Any entry type other than allow and
// deny (object, callback or compound allow entries, or anything unknown) is
// refused when it counts, since envmgr cannot tell what it grants.
func judgeObject(path string, role trustRole, s FileSecurity) string {
	p := shown(path)
	switch {
	case s.Reparse:
		return p + " is a link or reparse point"
	case role != roleFile && !s.Dir:
		return p + " is not a folder"
	case role == roleFile && s.Dir:
		return p + " is a folder"
	case !trustedOwner(s.Owner):
		return fmt.Sprintf("%s is owned by %s, not by Administrators, SYSTEM or TrustedInstaller", p, principal(s.Owner))
	case s.NullDACL:
		return p + " has no access list, so everyone may change it"
	}
	safe := safeOnObject
	if role == roleAncestor {
		safe = safeOnAncestor
	}
	for _, a := range s.ACEs {
		inheritOnly := a.Flags&AceInheritOnly != 0
		applies := !inheritOnly
		future := role == roleFolder && a.Flags&(AceObjectInherit|AceContainerInherit) != 0
		if !applies && !future {
			continue
		}
		switch a.Type {
		case AceDenied, aceDeniedObject, aceDeniedCallback, aceDeniedCallbackObject:
			continue
		case AceAllowed:
		default:
			return fmt.Sprintf("%s has an access entry of type %d that envmgr cannot judge", p, a.Type)
		}
		if trustedOwner(a.SID) || a.SID == sidOwnerRights || (a.SID == sidCreatorOwner && inheritOnly) {
			continue
		}
		bad := a.Mask &^ safe
		if bad == 0 {
			continue
		}
		switch {
		case role == roleAncestor:
			return fmt.Sprintf("%s may delete, rename or change the permissions of %s or its entries (%s)", principal(a.SID), p, rightsText(bad))
		case applies:
			return fmt.Sprintf("%s may change %s (%s)", principal(a.SID), p, rightsText(bad))
		default:
			return fmt.Sprintf("%s would be able to change files created later in %s (%s)", principal(a.SID), p, rightsText(bad))
		}
	}
	return ""
}

// The objects of choco's path, top down.
var chocoChain = []struct {
	path string
	role trustRole
}{
	{`C:\`, roleAncestor},
	{`C:\ProgramData`, roleAncestor},
	{`C:\ProgramData\chocolatey`, roleFolder},
	{`C:\ProgramData\chocolatey\bin`, roleFolder},
	{chocoPath, roleFile},
}

// ErrChocoUntrusted is matched by the errors of CheckChoco.
var ErrChocoUntrusted = errors.New("choco's folder is not safe to run choco from")

// localVolume is the device prefix of a local disk volume.
const localVolume = `\device\harddiskvolume`

// CheckChoco reports whether choco may be run from its fixed path,
// C:\ProgramData\chocolatey\bin\choco.exe: nil, or an error matching
// ErrChocoUntrusted that says what is wrong. choco runs as administrator,
// and a standard user may create folders in C:\ProgramData, so the folder is
// trusted only when:
//
//   - C: is a local fixed disk volume: not remote, not a subst drive, and
//     not redefined in this logon session (its device is the system-wide
//     one);
//   - C:\ProgramData\chocolatey, its bin folder and choco.exe are not
//     reparse points, are owned by Administrators, SYSTEM or TrustedInstaller,
//     have an access list, and no other principal may write, add, delete,
//     rename, change permissions or take ownership of them, now or (for the
//     two folders) on files created in them later;
//   - nobody else may delete or rename C:\ or C:\ProgramData or their
//     entries (which would let them move the chocolatey folder away and make
//     their own), nor change their permissions or owner;
//   - bin\choco.exe is a shim that starts C:\ProgramData\chocolatey\choco.exe
//     (as administrator too): that program must exist and pass the file
//     rules, and so must every other file directly in
//     C:\ProgramData\chocolatey (its .config, .manifest, any DLL beside it);
//   - the folders choco loads or runs code from (chocoCodeFolders: config,
//     helpers, extensions, redirects, tools and lib), when present, pass the
//     folder rules, and except for lib so does each of their direct entries
//     (a folder entry is judged as a folder and not entered).
//
// Not checked (no tree walk): the contents of subfolders of those folders
// (helpers\functions, each extension's files, every package under lib),
// the other subfolders of C:\ProgramData\chocolatey (logs, .chocolatey),
// the other shims in bin, and anything outside C:\ProgramData\chocolatey
// that choco or a package script runs.
//
// The rules of each object are judgeObject's. Anything that cannot be read
// or understood refuses. fsys must be a SecurityProbe and a DriveProbe
// (OSProbe is); paths are read without following links. Detection calls it
// before it reports choco usable, and the install engine calls it again just
// before it runs choco.
func CheckChoco(fsys Probe) error {
	return checkChoco(fsys, newDrives(fsys))
}

func checkChoco(fsys Probe, dr *drives) error {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrChocoUntrusted, fmt.Sprintf(format, a...))
	}
	info, err := dr.info('C')
	if err := CheckDrive('C', info, err); err != nil {
		return refuse("%s", strings.TrimPrefix(err.Error(), ErrDriveRefused.Error()+": "))
	}
	switch dev := strings.ToLower(info.Device); {
	case info.Type != DriveFixed:
		return refuse("C: is not a fixed local disk (drive type %d)", info.Type)
	case !strings.HasPrefix(dev, localVolume):
		return refuse("C: is %s, not a local disk volume", shown(info.Device))
	case info.Global == "":
		return refuse("the system-wide definition of C: cannot be read")
	case !strings.EqualFold(info.Global, info.Device):
		return refuse("C: is redefined in this session (%s; the system's C: is %s)", shown(info.Device), shown(info.Global))
	}
	sp, ok := fsys.(SecurityProbe)
	if !ok {
		return refuse("the probe cannot read file permissions")
	}
	// read reads one object; a missing optional one gives ok false.
	read := func(p string, optional bool) (s FileSecurity, ok bool, err error) {
		s, err = sp.FileSecurity(p)
		switch {
		case err == nil:
			return s, true, nil
		case optional && errors.Is(err, fs.ErrNotExist):
			return s, false, nil
		}
		return s, false, refuse("cannot read the owner and permissions of %s: %v", p, err)
	}
	judge := func(p string, role trustRole, s FileSecurity) error {
		if problem := judgeObject(p, role, s); problem != "" {
			return refuse("%s", problem)
		}
		return nil
	}
	// kindRole judges an entry by what it is: a folder by the folder rules
	// (not entered), anything else by the file rules.
	kindRole := func(s FileSecurity) trustRole {
		if s.Dir {
			return roleFolder
		}
		return roleFile
	}
	for _, o := range chocoChain {
		s, _, err := read(o.path, false)
		if err != nil {
			return err
		}
		if err := judge(o.path, o.role, s); err != nil {
			return err
		}
	}

	// What the shim runs. Without it the shim's target is unknown.
	s, ok, err := read(chocoProgram, true)
	if err != nil {
		return err
	}
	if !ok {
		return refuse("%s, the program %s runs, is missing", chocoProgram, chocoPath)
	}
	if err := judge(chocoProgram, roleFile, s); err != nil {
		return err
	}

	// The files beside it (its .config and .manifest, any DLL it would
	// load from its own folder). Its subfolders are judged only when
	// they hold code (below).
	entries, err := listForTrust(fsys, chocoRoot)
	if err != nil {
		return refuse("%v", err)
	}
	for _, name := range entries {
		p := chocoRoot + `\` + name
		s, ok, err := read(p, true)
		if err != nil {
			return err
		}
		if !ok || (s.Dir && !s.Reparse) {
			continue
		}
		if err := judge(p, roleFile, s); err != nil {
			return err
		}
	}

	// The folders choco loads or runs code from, when present, and what
	// they hold directly (entries that are folders are judged, not
	// entered).
	for _, f := range chocoCodeFolders {
		dir := chocoRoot + `\` + f.name
		s, ok, err := read(dir, true)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := judge(dir, roleFolder, s); err != nil {
			return err
		}
		if !f.list {
			continue
		}
		names, err := listForTrust(fsys, dir)
		if err != nil {
			return refuse("%v", err)
		}
		for _, name := range names {
			p := dir + `\` + name
			s, ok, err := read(p, true)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if err := judge(p, kindRole(s), s); err != nil {
				return err
			}
		}
	}
	return nil
}

// chocoRoot is choco's own folder; chocoProgram is the program the shim
// bin\choco.exe starts (choco's installer writes the shim pointing there).
const (
	chocoRoot    = `C:\ProgramData\chocolatey`
	chocoProgram = chocoRoot + `\choco.exe`
)

// chocoCodeFolders are the folders of chocoRoot that choco loads or runs
// code from as administrator: config (chocolatey.config chooses sources and
// features), helpers (the PowerShell module and Chocolatey.PowerShell.dll of
// every package script), extensions (loaded into choco), redirects (older
// shim targets), tools (7z, shimgen, checksum, run by choco). With list, the
// direct entries are judged too. lib holds the installed packages, whose
// scripts choco runs on upgrade and uninstall: only the folder itself is
// judged (no tree walk).
var chocoCodeFolders = []struct {
	name string
	list bool
}{
	{"config", true}, {"helpers", true}, {"extensions", true}, {"redirects", true}, {"tools", true}, {"lib", false},
}

// listForTrust lists a folder's entry names for CheckChoco. A listing that
// may have been cut at maxDirEntries is refused: an entry left out would not
// be judged.
func listForTrust(fsys Probe, dir string) ([]string, error) {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("cannot list %s: %v", dir, err)
	}
	if len(entries) >= maxDirEntries {
		return nil, fmt.Errorf("%s has too many entries to check (%d or more)", dir, maxDirEntries)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		n := e.Name()
		if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `\/:`) || !cleanText(n) {
			return nil, fmt.Errorf("%s holds an entry named %s that envmgr cannot judge", dir, shown(n))
		}
		names = append(names, n)
	}
	return names, nil
}
