package platform

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func TestWinLinkTarget(t *testing.T) {
	dir := `C:\Users\ana\bin`
	for target, want := range map[string]string{
		`D:\tools\x.exe`:          `D:\tools\x.exe`,
		`\??\D:\tools`:            `D:\tools`,
		`\\?\D:\tools`:            `D:\tools`,
		`..\real\x.exe`:           `C:\Users\ana\real\x.exe`,
		`x.exe`:                   `C:\Users\ana\bin\x.exe`,
		`..\..\..\..\..\..\x.exe`: `C:\x.exe`,
		// A single leading backslash: an NT object-manager path (Readlink
		// returns every substitute name but \??\X: and \??\UNC\ as it is)
		// or a path from the drive root; they cannot be told apart.
		`\Tools\x.exe`:                        "",
		`\Device\Mup\server\share\x.exe`:      "",
		`\Device\Mup\;Z:0\server\share\x.exe`: "",
		`\Device\LanmanRedirector\srv\s\x`:    "",
		`\Device\HarddiskVolume3\x.exe`:       "",
		`\DosDevices\UNC\server\share\x`:      "",
		`\DosDevices\C:\x.exe`:                "",
		`\GLOBAL??\UNC\server\share\x`:        "",
		`\GLOBAL??\C:\x.exe`:                  "",
		`\RPC Control\x`:                      "",
		`\Windows\x.exe`:                      "",
		`/Device/Mup/server/share/x.exe`:      "",
		`\`:                                   "",
		`D:/tools//x.exe`:                     `D:\tools\x.exe`,
		`\\server\share\x.exe`:                "",
		`\??\UNC\server\share`:                "",
		`\\?\UNC\server\share`:                "",
		`\\?\Volume{1234}\x`:                  "",
		`\\.\pipe\x`:                          "",
		`D:x.exe`:                             "",
		`C:\a\NUL`:                            "",
		`C:\a:stream`:                         "",
	} {
		got, why := winLinkTarget(dir, target)
		switch {
		case want == "" && why == "":
			t.Errorf("%s: accepted as %s", target, got)
		case want != "" && got != want:
			t.Errorf("%s: %q (%s), want %s", target, got, why, want)
		}
	}
}

func TestWindowsLinkCheck(t *testing.T) {
	p := newFakeProbe("windows")
	p.addFile(`D:\real\tool.exe`, fakeNode{mode: 0o644})
	p.addFile(`C:\links\share.exe`, link(`\\server\share\tool.exe`))
	p.addFile(`C:\links\dir`, link(`\\server\share`))
	p.addFile(`C:\links\local.exe`, link(`D:\real\tool.exe`))
	p.addFile(`C:\links\rel`, link(`..\links2`))
	p.addFile(`C:\links2\x.exe`, link(`Z:\x.exe`))
	p.addFile(`C:\links\loop`, link(`C:\links\loop`))
	// NT-form targets: read as from the drive root they reach a missing
	// C:\Device element, which would end the check and accept the link,
	// while Windows follows them to a share.
	p.addFile(`C:\links\mup.exe`, link(`\Device\Mup\server\share\x.exe`))
	p.addFile(`C:\links\dosdev`, link(`\DosDevices\UNC\server\share`))
	p.addFile(`C:\links\global`, link(`\GLOBAL??\UNC\server\share`))
	p.addFile(`C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`, fakeNode{mode: fs.ModeIrregular, irregularSize0: true})
	p.drives['Z'] = fakeDrive{info: DriveInfo{Device: `\Device\Mup\;Z:0\server\share`, Type: DriveRemote}}
	dr := newDrives(p)
	check := WindowsLinkCheck(p, dr.check)
	for path, ok := range map[string]bool{
		`D:\real\tool.exe`:   true,
		`C:\links\local.exe`: true,
		`C:\missing\x.exe`:   true, // nothing to follow; the lookup finds nothing
		`C:\Users\ana\AppData\Local\Microsoft\WindowsApps\winget.exe`: true, // not a readable link
		`C:\links\share.exe`: false,
		`C:\links\dir\x.exe`: false,
		`C:\links\rel\x.exe`: false, // a chain that ends on a share drive
		`C:\links\loop`:      false,
		`\\server\share\x`:   false,
		`C:\links\mup.exe`:   false,
		`C:\links\dosdev\x`:  false,
		`C:\links\global\x`:  false,
	} {
		got, err := check(path)
		switch {
		case ok && (err != nil || got != path):
			t.Errorf("%s: %q, %v", path, got, err)
		case !ok && err == nil:
			t.Errorf("%s: accepted", path)
		}
	}
	for _, c := range p.calls {
		target := strings.SplitN(c, " ", 2)[1]
		if !strings.HasPrefix(c, "drive ") && (strings.HasPrefix(target, `\\`) || strings.HasPrefix(target, `Z:`) || strings.HasPrefix(strings.ToLower(target), `c:\device`) ||
			strings.HasPrefix(strings.ToLower(target), `c:\dosdevices`) || strings.HasPrefix(strings.ToLower(target), `c:\global??`)) {
			t.Errorf("probed %q", c)
		}
	}
	if _, err := WindowsLinkCheck(nil, nil)(`C:\x`); !errors.Is(err, ErrPathRefused) {
		t.Errorf("no link probe: %v", err)
	}
	if _, err := check(`C:\links\share.exe`); !errors.Is(err, ErrPathRefused) || !strings.Contains(err.Error(), `\\server\share`) {
		t.Errorf("message: %v", err)
	}
}

// Detection on Windows never follows a local link to a share: not on PATH,
// not for SCOOP.
func TestWindowsDetectionRefusesLinksToShares(t *testing.T) {
	p := newFakeProbe("windows")
	p.addFile(`C:\tools`, link(`\\server\share\tools`))
	p.addFile(`C:\Users\ana\scoop`, link(`\\server\share\scoop`))
	for _, i := range DetectManagers(winMachine, []string{`Path=C:\tools`, `USERPROFILE=C:\Users\ana`}, p) {
		if i.Usable {
			t.Errorf("usable through a link to a share: %+v", i)
		}
	}
	for _, c := range p.calls {
		if target := strings.SplitN(c, " ", 2)[1]; strings.HasPrefix(target, `\\`) {
			t.Errorf("probed %q", c)
		}
	}
	// Without a LinkProbe nothing is looked at on Windows.
	p = newFakeProbe("windows")
	p.addFile(`C:\tools\winget.exe`, fakeNode{mode: 0o644})
	if i := find(DetectManagers(winMachine, []string{`Path=C:\tools`}, driveOnly{minimalProbe{p}}), pkgid.Winget); i.Usable {
		t.Errorf("usable without links: %+v", i)
	}
}

// Docker Desktop's host drive mounts are refused like /mnt/<letter>.
func TestWSLRefusesDockerDesktopMounts(t *testing.T) {
	p := newFakeProbe("linux")
	p.addFile("/run/desktop/mnt/host/c/tools/brew", fakeNode{mode: 0o755})
	p.addFile("/usr/local/bin/brew", link("/run/desktop/mnt/host/c/tools/brew"))
	for _, env := range [][]string{{"PATH=/run/desktop/mnt/host/c/tools"}, {"PATH=/usr/local/bin"}, {"PATH=//run/desktop/mnt/host/./c/tools"}} {
		if i := find(DetectManagers(wslUbuntu(), env, p), pkgid.Brew); i.Usable {
			t.Errorf("%v: %+v", env, i)
		}
	}
	noForbiddenCall(t, "docker desktop", p)
	for path, want := range map[string]bool{
		"/run/desktop/mnt/host/c": true, "/run/desktop/mnt/host/d/x": true, "/run/desktop/mnt/host": false,
		"/run/desktop/mnt/host/wsl": false, "/run/desktop": false,
	} {
		if got := WSLForbidden(path); got != want {
			t.Errorf("WSLForbidden(%s) = %v", path, got)
		}
	}
}
