package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

const userSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

const (
	fullControl = 0x1F01FF
	readExecute = 0x1200A9
	modify      = 0x1301BF
	writeOnly   = 0x116 // WD, AD, WEA, WA: "Write" in icacls
	oici        = AceObjectInherit | AceContainerInherit
)

func allow(sid string, mask uint32, flags uint8) ACE {
	return ACE{Type: AceAllowed, Flags: flags, Mask: mask, SID: sid}
}

func sec(dir bool, owner string, aces ...ACE) FileSecurity {
	return FileSecurity{Dir: dir, Owner: owner, ACEs: aces}
}

// The access lists of this machine's real choco path (read with Get-Acl
// on 2026-11-29), which must be trusted.
var realChain = map[string]FileSecurity{
	`C:\`: sec(true, sidTrustedInstall,
		allow(sidAuthenticated, rightAppendData, 0),
		allow(sidAuthenticated, 0xE0010000, oici|AceInheritOnly), // Modify, inherit-only
		allow(sidSystem, fullControl, oici), allow(sidAdministrators, fullControl, oici),
		allow(sidUsers, readExecute, oici),
		allow("S-1-15-3-65536-1888954469-739942743-1668119174-2468466756-4239452838-1296943325-355587736-700089176", 0x1000A1, 0)),
	`C:\ProgramData`: sec(true, sidSystem,
		allow(sidCreatorOwner, rightGenericAll, oici|AceInheritOnly),
		allow(sidSystem, fullControl, oici), allow(sidAdministrators, fullControl, oici),
		allow(sidUsers, readExecute, oici), allow(sidUsers, writeOnly|rightSynchronize, AceContainerInherit)),
	`C:\ProgramData\chocolatey`: sec(true, sidAdministrators,
		allow(sidSystem, fullControl, oici), allow(sidAdministrators, fullControl, oici), allow(sidUsers, readExecute, oici)),
	`C:\ProgramData\chocolatey\bin`: sec(true, sidAdministrators,
		allow(sidSystem, fullControl, oici|AceInherited), allow(sidAdministrators, fullControl, oici|AceInherited),
		allow(sidUsers, readExecute, oici|AceInherited)),
	chocoPath: sec(false, sidAdministrators,
		allow(sidSystem, fullControl, AceInherited), allow(sidAdministrators, fullControl, AceInherited),
		allow(sidUsers, readExecute, AceInherited)),
}

// chocoLayout is the layout of this machine's real choco folder (listed on
// 2026-11-29), shortened.
var chocoLayout = []string{
	chocoPath, chocoProgram, chocoRoot + `\choco.exe.manifest`, chocoRoot + `\choco.exe.ignore`, chocoRoot + `\CREDITS.txt`,
	chocoRoot + `\bin\RefreshEnv.cmd`,
	chocoRoot + `\config\chocolatey.config`,
	chocoRoot + `\helpers\chocolateyInstaller.psm1`, chocoRoot + `\helpers\Chocolatey.PowerShell.dll`,
	chocoRoot + `\helpers\functions\Install-ChocolateyPackage.ps1`,
	chocoRoot + `\extensions\chocolatey-core\chocolatey-core.psm1`,
	chocoRoot + `\redirects\choco.exe`, chocoRoot + `\tools\7z.exe`, chocoRoot + `\tools\shimgen.exe`,
	chocoRoot + `\lib\nvm\tools\chocolateyInstall.ps1`, chocoRoot + `\logs\chocolatey.log`,
	chocoRoot + `\.chocolatey\nvm.1.0\.files`,
}

func chocoProbe(over map[string]FileSecurity) *fakeProbe {
	p := newFakeProbe("windows")
	for _, f := range chocoLayout {
		p.addFile(f, fakeNode{mode: 0o644, content: "MZ"})
	}
	for k, v := range realChain {
		p.security[k] = v
	}
	for k, v := range over {
		p.security[k] = v
	}
	return p
}

func TestCheckChocoTrustsTheRealMachinesFolder(t *testing.T) {
	if err := CheckChoco(chocoProbe(nil)); err != nil {
		t.Fatal(err)
	}
	if i := find(DetectManagers(winMachine, nil, chocoProbe(nil)), pkgid.Choco); !i.Usable || i.Path != chocoPath {
		t.Fatalf("%+v", i)
	}
}

func TestJudgeObject(t *testing.T) {
	const f, d, a = roleFile, roleFolder, roleAncestor
	cases := []struct {
		name string
		role trustRole
		s    FileSecurity
		want string // "" or a part of the problem
	}{
		{"trusted folder", d, trustedSecurity(true), ""},
		{"trusted file", f, trustedSecurity(false), ""},
		{"TrustedInstaller owner", f, sec(false, sidTrustedInstall), ""},
		{"SYSTEM owner, empty access list", d, sec(true, sidSystem), ""},
		{"reparse point", d, FileSecurity{Dir: true, Reparse: true, Owner: sidAdministrators}, "link or reparse point"},
		{"folder expected", d, sec(false, sidAdministrators), "is not a folder"},
		{"file expected", f, sec(true, sidAdministrators), "is a folder"},
		{"owned by a user", d, sec(true, userSID), "owned by the account " + userSID},
		{"owned by Users", f, sec(false, sidUsers), `owned by BUILTIN\Users`},
		{"no owner", f, sec(false, ""), "owned by an unnamed account"},
		{"NULL DACL", d, FileSecurity{Dir: true, Owner: sidAdministrators, NullDACL: true}, "no access list"},
		{"Users may add files", d, sec(true, sidAdministrators, allow(sidUsers, readExecute|rightWriteData, oici)), `BUILTIN\Users may change`},
		{"Everyone full control on the file", f, sec(false, sidAdministrators, allow(sidEveryone, fullControl, 0)), "Everyone may change"},
		{"a user may delete the file", f, sec(false, sidAdministrators, allow(userSID, readExecute|rightDelete, 0)), "delete or rename"},
		{"write attributes", f, sec(false, sidAdministrators, allow(sidUsers, rightWriteAttribute, 0)), "write attributes"},
		{"write EAs", f, sec(false, sidAdministrators, allow(sidUsers, rightWriteEA, 0)), "extended attributes"},
		{"change permissions", f, sec(false, sidAdministrators, allow(sidUsers, rightWriteDAC, 0)), "change permissions"},
		{"take ownership", f, sec(false, sidAdministrators, allow(sidUsers, rightWriteOwner, 0)), "take ownership"},
		{"generic write", f, sec(false, sidAdministrators, allow(sidUsers, rightGenericWrite, 0)), "write"},
		{"generic all", d, sec(true, sidAdministrators, allow(sidUsers, rightGenericAll, 0)), "full control"},
		{"delete children", d, sec(true, sidAdministrators, allow(sidUsers, rightDeleteChild, 0)), "delete entries"},
		{"unknown right bit", f, sec(false, sidAdministrators, allow(sidUsers, 0x200, 0)), "unknown rights 0x200"},
		{"inherit-only write on a folder counts for later files", d,
			sec(true, sidAdministrators, allow(sidUsers, rightWriteData, AceObjectInherit|AceInheritOnly)), "files created later"},
		{"inherit-only write on a file does not apply", f,
			sec(false, sidAdministrators, allow(sidUsers, rightWriteData, AceInheritOnly)), ""},
		{"inherit-only CREATOR OWNER is ignored", d,
			sec(true, sidAdministrators, allow(sidCreatorOwner, rightGenericAll, oici|AceInheritOnly)), ""},
		{"CREATOR OWNER that applies is not ignored", d,
			sec(true, sidAdministrators, allow(sidCreatorOwner, fullControl, 0)), "CREATOR OWNER may change"},
		{"inherit-only CREATOR GROUP counts", d,
			sec(true, sidAdministrators, allow(sidCreatorGroup, rightGenericAll, oici|AceInheritOnly)), "CREATOR GROUP would be able"},
		{"OWNER RIGHTS applies to the checked owner", f, sec(false, sidAdministrators, allow(sidOwnerRights, fullControl, 0)), ""},
		{"deny entries are skipped", f, sec(false, sidAdministrators, ACE{Type: AceDenied, Mask: fullControl, SID: sidEveryone}), ""},
		{"object allow entry", f, sec(false, sidAdministrators, ACE{Type: 5, Mask: readExecute}), "type 5"},
		{"callback allow entry", d, sec(true, sidAdministrators, ACE{Type: 9, Mask: readExecute, Flags: oici}), "type 9"},
		{"unknown entry inherit-only on a file", f, sec(false, sidAdministrators, ACE{Type: 0x42, Flags: AceInheritOnly}), ""},
		{"ancestor: Users may add folders and write attributes", a,
			sec(true, sidSystem, allow(sidUsers, writeOnly|rightSynchronize|rightGenericWrite, AceContainerInherit)), ""},
		{"ancestor: inherit-only modify does not count", a,
			sec(true, sidTrustedInstall, allow(sidAuthenticated, 0xE0010000, oici|AceInheritOnly)), ""},
		{"ancestor: Users may delete entries", a,
			sec(true, sidSystem, allow(sidUsers, rightDeleteChild, 0)), "delete, rename or change the permissions"},
		{"ancestor: Users may delete it", a, sec(true, sidSystem, allow(sidUsers, rightDelete, 0)), "delete or rename"},
		{"ancestor: Users may change permissions", a, sec(true, sidSystem, allow(sidUsers, rightWriteDAC, 0)), "change permissions"},
		{"ancestor: owned by a user", a, sec(true, userSID), "owned by"},
		{"ancestor: a junction", a, FileSecurity{Dir: true, Reparse: true, Owner: sidSystem}, "reparse point"},
	}
	for _, c := range cases {
		got := judgeObject(`C:\x`, c.role, c.s)
		switch {
		case c.want == "" && got != "":
			t.Errorf("%s: refused: %s", c.name, got)
		case c.want != "" && !strings.Contains(got, c.want):
			t.Errorf("%s: %q, want it to contain %q", c.name, got, c.want)
		}
	}
}

// minimalProbe is a Probe with none of the optional parts.
type minimalProbe struct{ p *fakeProbe }

func (m minimalProbe) Stat(p string) (fs.FileInfo, error)      { return m.p.Stat(p) }
func (m minimalProbe) ReadDir(p string) ([]fs.DirEntry, error) { return m.p.ReadDir(p) }
func (m minimalProbe) ReadFile(p string) ([]byte, error)       { return m.p.ReadFile(p) }

// driveOnly adds DriveProbe to a minimal probe.
type driveOnly struct{ minimalProbe }

func (d driveOnly) Drive(l byte) (DriveInfo, error) { return d.p.Drive(l) }

func TestCheckChocoRefusals(t *testing.T) {
	userBin := realChain[`C:\ProgramData\chocolatey\bin`]
	userBin.ACEs = append(append([]ACE(nil), userBin.ACEs...), allow(sidUsers, modify, oici))
	cases := []struct {
		name  string
		probe Probe
		want  string
	}{
		{"folder made by a user", chocoProbe(map[string]FileSecurity{`C:\ProgramData\chocolatey`: sec(true, userSID, allow(userSID, fullControl, oici))}),
			`C:\ProgramData\chocolatey is owned by the account ` + userSID},
		{"Users may modify bin", chocoProbe(map[string]FileSecurity{`C:\ProgramData\chocolatey\bin`: userBin}),
			`BUILTIN\Users may change C:\ProgramData\chocolatey\bin`},
		{"choco.exe is a link", chocoProbe(map[string]FileSecurity{chocoPath: {Reparse: true, Owner: sidAdministrators}}), "link or reparse point"},
		{"bin is a junction", chocoProbe(map[string]FileSecurity{`C:\ProgramData\chocolatey\bin`: {Dir: true, Reparse: true, Owner: sidAdministrators}}), "reparse point"},
		{"Users may rename the chocolatey folder", chocoProbe(map[string]FileSecurity{`C:\ProgramData`: sec(true, sidSystem, allow(sidUsers, rightDeleteChild, AceContainerInherit))}),
			`C:\ProgramData or its entries`},
		{"NULL DACL on choco.exe", chocoProbe(map[string]FileSecurity{chocoPath: {Owner: sidAdministrators, NullDACL: true}}), "no access list"},
		{"cannot read", func() Probe {
			p := chocoProbe(nil)
			delete(p.security, `C:\ProgramData`)
			p.dirs = map[string]bool{} // C:\ProgramData does not exist for FileSecurity
			delete(p.files, chocoPath)
			p.security[chocoPath] = realChain[chocoPath]
			return p
		}(), `cannot read the owner and permissions of C:\ProgramData`},
		{"no security probe", driveOnly{minimalProbe{chocoProbe(nil)}}, "cannot read file permissions"},
		{"no drive probe", minimalProbe{chocoProbe(nil)}, "cannot tell whether C: is a network drive"},
	}
	drive := func(info DriveInfo, err error) Probe {
		p := chocoProbe(nil)
		p.drives['C'] = fakeDrive{info, err}
		return p
	}
	cases = append(cases, []struct {
		name  string
		probe Probe
		want  string
	}{
		{"C: is a mapped share", drive(DriveInfo{Device: `\Device\LanmanRedirector\;C:0000000000012345\server\share`, Type: DriveFixed}, nil), "C: is a network drive"},
		{"C: reported remote", drive(DriveInfo{Device: `\Device\SomeRdr\x`, Global: `\Device\SomeRdr\x`, Type: DriveRemote}, nil), "network drive"},
		{"C: is a subst drive", drive(DriveInfo{Device: `\??\D:\evil`, Global: fakeVolume, Type: DriveFixed}, nil), `C: is \??\D:\evil, not a local disk volume`},
		{"C: is removable", drive(DriveInfo{Device: `\Device\HarddiskVolume9`, Global: `\Device\HarddiskVolume9`, Type: DriveRemovable}, nil), "not a fixed local disk"},
		{"C: redefined in this session", drive(DriveInfo{Device: `\Device\HarddiskVolume9`, Global: fakeVolume, Type: DriveFixed}, nil), "redefined in this session"},
		{"no global definition", drive(DriveInfo{Device: fakeVolume, Type: DriveFixed}, nil), "system-wide definition"},
		{"drive error", drive(DriveInfo{}, errors.New("boom")), "boom"},
	}...)
	for _, c := range cases {
		err := CheckChoco(c.probe)
		if err == nil || !errors.Is(err, ErrChocoUntrusted) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want ErrChocoUntrusted containing %q", c.name, err, c.want)
		}
	}
}

// What the bin shim runs (C:\ProgramData\chocolatey\choco.exe), the files
// beside it and the folders choco loads code from are judged too; deeper
// contents are not (documented limit).
func TestCheckChocoProgramAndCodeFolders(t *testing.T) {
	writable := func(dir bool) FileSecurity {
		s := trustedSecurity(dir)
		s.ACEs = append(s.ACEs, allow(sidUsers, modify, 0))
		return s
	}
	userOwned := sec(false, userSID)
	cases := []struct {
		name  string
		setup func(p *fakeProbe)
		want  string // "" means trusted
	}{
		{"the real layout", func(*fakeProbe) {}, ""},
		{"shim target missing", func(p *fakeProbe) { delete(p.files, chocoProgram) }, chocoProgram + ", the program " + chocoPath + " runs, is missing"},
		{"shim target owned by a user", func(p *fakeProbe) { p.security[chocoProgram] = userOwned }, chocoProgram + " is owned by"},
		{"shim target writable by Users", func(p *fakeProbe) { p.security[chocoProgram] = writable(false) }, `BUILTIN\Users may change ` + chocoProgram},
		{"shim target is a link", func(p *fakeProbe) { p.addFile(chocoProgram, link(`C:\Users\ana\evil.exe`)) }, "link or reparse point"},
		{"shim target is a folder", func(p *fakeProbe) {
			delete(p.files, chocoProgram)
			p.addDir(chocoProgram)
		}, chocoProgram + " is a folder"},
		{"writable choco.exe.config", func(p *fakeProbe) {
			p.addFile(chocoRoot+`\choco.exe.config`, fakeNode{mode: 0o644})
			p.security[chocoRoot+`\choco.exe.config`] = writable(false)
		}, `choco.exe.config`},
		{"a DLL beside it owned by a user", func(p *fakeProbe) {
			p.addFile(chocoRoot+`\version.dll`, fakeNode{mode: 0o644})
			p.security[chocoRoot+`\version.dll`] = userOwned
		}, `version.dll is owned by`},
		{"a junction among its folders", func(p *fakeProbe) {
			p.security[chocoRoot+`\logs`] = FileSecurity{Dir: true, Reparse: true, Owner: sidAdministrators}
		}, `logs is a link or reparse point`},
		{"logs writable by Users (not code)", func(p *fakeProbe) { p.security[chocoRoot+`\logs`] = writable(true) }, ""},
		{"helpers writable", func(p *fakeProbe) { p.security[chocoRoot+`\helpers`] = writable(true) }, `may change C:\ProgramData\chocolatey\helpers`},
		{"helpers DLL writable", func(p *fakeProbe) {
			p.security[chocoRoot+`\helpers\Chocolatey.PowerShell.dll`] = writable(false)
		}, `Chocolatey.PowerShell.dll`},
		{"helpers\\functions writable", func(p *fakeProbe) { p.security[chocoRoot+`\helpers\functions`] = writable(true) }, `helpers\functions`},
		{"a file under helpers\\functions (not entered)", func(p *fakeProbe) {
			p.security[chocoRoot+`\helpers\functions\Install-ChocolateyPackage.ps1`] = writable(false)
		}, ""},
		{"an extension folder writable", func(p *fakeProbe) { p.security[chocoRoot+`\extensions\chocolatey-core`] = writable(true) }, `extensions\chocolatey-core`},
		{"an extension's file (not entered)", func(p *fakeProbe) {
			p.security[chocoRoot+`\extensions\chocolatey-core\chocolatey-core.psm1`] = writable(false)
		}, ""},
		{"config file writable", func(p *fakeProbe) { p.security[chocoRoot+`\config\chocolatey.config`] = writable(false) }, `chocolatey.config`},
		{"redirects shim owned by a user", func(p *fakeProbe) { p.security[chocoRoot+`\redirects\choco.exe`] = userOwned }, `redirects\choco.exe is owned by`},
		{"tools 7z writable", func(p *fakeProbe) { p.security[chocoRoot+`\tools\7z.exe`] = writable(false) }, `tools\7z.exe`},
		{"lib writable", func(p *fakeProbe) { p.security[chocoRoot+`\lib`] = writable(true) }, `may change C:\ProgramData\chocolatey\lib`},
		{"a package script under lib (not entered)", func(p *fakeProbe) {
			p.security[chocoRoot+`\lib\nvm\tools\chocolateyInstall.ps1`] = writable(false)
			p.security[chocoRoot+`\lib\nvm`] = writable(true)
		}, ""},
		{"no code folders at all", func(p *fakeProbe) {
			for _, f := range chocoCodeFolders {
				for k := range p.files {
					if strings.HasPrefix(k, chocoRoot+`\`+f.name+`\`) {
						delete(p.files, k)
					}
				}
				for k := range p.dirs {
					if k == chocoRoot+`\`+f.name || strings.HasPrefix(k, chocoRoot+`\`+f.name+`\`) {
						delete(p.dirs, k)
					}
				}
			}
		}, ""},
		{"an entry that cannot be read", func(p *fakeProbe) {
			p.securityErr[chocoRoot+`\tools\shimgen.exe`] = errors.New("access denied")
		}, `cannot read the owner and permissions of C:\ProgramData\chocolatey\tools\shimgen.exe: access denied`},
		{"a code folder that cannot be read", func(p *fakeProbe) {
			p.securityErr[chocoRoot+`\extensions`] = errors.New("access denied")
		}, `extensions: access denied`},
		{"too many entries to list", func(p *fakeProbe) {
			for i := 0; i < maxDirEntries; i++ {
				p.addFile(fmt.Sprintf(`%s\tools\f%03d.dll`, chocoRoot, i), fakeNode{mode: 0o644})
			}
		}, "too many entries"},
	}
	for _, c := range cases {
		p := chocoProbe(nil)
		c.setup(p)
		err := CheckChoco(p)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !errors.Is(err, ErrChocoUntrusted) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// Detection reports an untrusted choco as not usable, saying what is wrong
// and offering no install page.
func TestDetectionRefusesAnUntrustedChocoFolder(t *testing.T) {
	p := chocoProbe(map[string]FileSecurity{`C:\ProgramData\chocolatey`: sec(true, userSID)})
	got := find(DetectManagers(winMachine, []string{`ProgramData=C:\ProgramData`}, p), pkgid.Choco)
	if got.Usable || got.HowTo != "" || !strings.Contains(got.Why, "owned by the account "+userSID) || !strings.Contains(got.Why, chocoPath) || !strings.Contains(got.Why, "elevated") {
		t.Fatalf("%+v", got)
	}
}

func TestRemoteDevice(t *testing.T) {
	for dev, want := range map[string]bool{
		`\Device\HarddiskVolume3`:                                   false,
		`\Device\LanmanRedirector\;Z:0000000000012345\server\share`: true,
		`\device\mup\;Z:000\server\share`:                           true,
		`\Device\WebDavRedirector\;W:0\host\DavWWWRoot`:             true,
		`\Device\RdpDr\;C:1\tsclient\C`:                             true,
		`\Device\P9Rdr\;W:0\wsl$\Ubuntu`:                            true,
		`\??\UNC\server\share\x`:                                    true,
		`\??\C:\folder`:                                             false,
		`\Device\Mupx`:                                              false,
		`\Device\CdRom0`:                                            false,
	} {
		if got := remoteDevice(dev); got != want {
			t.Errorf("remoteDevice(%s) = %v", dev, got)
		}
	}
	if l, ok := substDrive(`\??\d:\x`); !ok || l != 'D' {
		t.Errorf("substDrive = %c %v", l, ok)
	}
	if _, ok := substDrive(`\??\UNC\s\x`); ok {
		t.Error("UNC read as a drive")
	}
}

func TestCheckDrive(t *testing.T) {
	cases := []struct {
		info DriveInfo
		err  error
		want string
	}{
		{DriveInfo{Device: fakeVolume, Type: DriveFixed}, nil, ""},
		{DriveInfo{Device: `\Device\CdRom0`, Type: DriveCDROM}, nil, ""},
		{DriveInfo{Device: `\Device\HarddiskVolume8`, Type: DriveRemovable}, nil, ""},
		{DriveInfo{Device: `\??\C:\x`, Type: DriveFixed}, nil, ""}, // subst of a local folder: a documented limit
		{DriveInfo{Device: `\Device\X`, Type: DriveRemote}, nil, "network drive"},
		{DriveInfo{Device: `\Device\Mup\;Z:0\s\s`, Type: DriveFixed}, nil, "network drive"},
		{DriveInfo{Type: DriveNoRootDir}, nil, "no drive"},
		{DriveInfo{Type: DriveUnknown}, nil, "unknown"},
		{DriveInfo{}, errors.New("nope"), "cannot tell"},
	}
	for _, c := range cases {
		err := CheckDrive('z', c.info, c.err)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%+v: %v", c.info, err)
		case c.want != "" && (err == nil || !errors.Is(err, ErrDriveRefused) || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Z:")):
			t.Errorf("%+v: %v, want %q", c.info, err, c.want)
		}
	}
}

// remoteZ is a Windows fake whose Z: is a mapped share.
func remoteZ() *fakeProbe {
	p := newFakeProbe("windows")
	p.drives['Z'] = fakeDrive{info: DriveInfo{Device: `\Device\LanmanRedirector\;Z:0000000000012345\server\share`, Type: DriveRemote}}
	return p
}

func noCallOnDrive(t *testing.T, what string, p *fakeProbe, letter string) {
	t.Helper()
	for _, c := range p.calls {
		target := strings.SplitN(c, " ", 2)[1]
		if strings.HasPrefix(strings.ToUpper(target), letter+`:\`) {
			t.Errorf("%s: probed %q", what, c)
		}
	}
}

// A drive the system reports as remote is refused before anything on it is
// looked at: PATH entries, SCOOP, LOCALAPPDATA and choco's fixed path.
func TestRemoteDrivesAreNeverLookedAt(t *testing.T) {
	alias := fakeNode{mode: fs.ModeIrregular, irregularSize0: true}

	p := remoteZ()
	p.addFile(`Z:\bin\winget.exe`, fakeNode{mode: 0o644})
	if got := find(DetectManagers(winMachine, []string{`Path=Z:\bin`}, p), pkgid.Winget); got.Usable {
		t.Errorf("winget from a share: %+v", got)
	}
	noCallOnDrive(t, "Path", p, "Z")

	p = remoteZ()
	p.addFile(`Z:\scoop\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	got := find(DetectManagers(winMachine, []string{`SCOOP=Z:\scoop`}, p), pkgid.Scoop)
	if got.Usable || !strings.Contains(got.Why, "Z: is a network drive") || got.HowTo != "" {
		t.Errorf("scoop on a share: %+v", got)
	}
	noCallOnDrive(t, "SCOOP", p, "Z")

	p = remoteZ()
	p.addFile(`Z:\Users\ana\scoop\apps\scoop\current\bin\scoop.ps1`, fakeNode{mode: 0o644})
	if got := find(DetectManagers(winMachine, []string{`USERPROFILE=Z:\Users\ana`}, p), pkgid.Scoop); got.Usable || !strings.Contains(got.Why, "network drive") {
		t.Errorf("scoop under a roaming profile on a share: %+v", got)
	}
	noCallOnDrive(t, "USERPROFILE", p, "Z")

	p = remoteZ()
	p.addFile(`Z:\Local\Microsoft\WindowsApps\winget.exe`, alias)
	got = find(DetectManagers(winMachine, []string{`LOCALAPPDATA=Z:\Local`}, p), pkgid.Winget)
	if got.Usable || !strings.Contains(got.Why, "network drive") {
		t.Errorf("winget alias on a share: %+v", got)
	}
	noCallOnDrive(t, "LOCALAPPDATA", p, "Z")

	p = chocoProbe(nil)
	p.drives['C'] = fakeDrive{info: DriveInfo{Device: `\Device\Mup\;C:0\server\share`, Type: DriveRemote}}
	got = find(DetectManagers(winMachine, nil, p), pkgid.Choco)
	if got.Usable || !strings.Contains(got.Why, "C: is a network drive") {
		t.Errorf("choco on a share: %+v", got)
	}
	noCallOnDrive(t, "choco", p, "C")

	// A drive whose type cannot be read is refused the same way.
	p = newFakeProbe("windows")
	p.drives['D'] = fakeDrive{err: errors.New("access denied")}
	p.addFile(`D:\tools\winget.exe`, fakeNode{mode: 0o644})
	if got := find(DetectManagers(winMachine, []string{`Path=D:\tools`}, p), pkgid.Winget); got.Usable {
		t.Errorf("unknown drive used: %+v", got)
	}
	noCallOnDrive(t, "unknown drive", p, "D")

	// The drive type is asked once per letter.
	p = newFakeProbe("windows")
	DetectManagers(winMachine, []string{`Path=C:\a;C:\b;C:\c`, `USERPROFILE=C:\Users\ana`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`}, p)
	n := 0
	for _, c := range p.calls {
		if c == "drive C:" {
			n++
		}
	}
	if n == 0 || n > 2 { // detection's cache, and CheckChoco's own read when choco exists
		t.Errorf("drive C: asked %d times", n)
	}
}

// A probe without DriveProbe cannot tell a share from a disk: nothing is
// looked at on Windows.
func TestWindowsProbeWithoutDrivesLooksAtNothing(t *testing.T) {
	p := newFakeProbe("windows")
	p.addFile(`C:\tools\winget.exe`, fakeNode{mode: 0o644})
	p.addFile(chocoPath, fakeNode{mode: 0o644})
	for _, i := range DetectManagers(winMachine, []string{`Path=C:\tools`, `USERPROFILE=C:\Users\ana`}, minimalProbe{p}) {
		if i.Usable {
			t.Errorf("usable without drive types: %+v", i)
		}
	}
	for _, c := range p.calls {
		if !strings.HasPrefix(c, "drive ") {
			t.Errorf("probed %q", c)
		}
	}
}
