package platform

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// os-release fixtures, kept inline (phase 4 owns this package's testdata).
const (
	debian13 = `PRETTY_NAME="Debian GNU/Linux 13 (trixie)"
NAME="Debian GNU/Linux"
VERSION_ID="13"
VERSION="13 (trixie)"
VERSION_CODENAME=trixie
DEBIAN_VERSION_FULL=13.1
ID=debian
HOME_URL="https://www.debian.org/"
SUPPORT_URL="https://www.debian.org/support"
BUG_REPORT_URL="https://bugs.debian.org/"
`
	ubuntu2604 = `PRETTY_NAME="Ubuntu 26.04 LTS"
NAME="Ubuntu"
VERSION_ID="26.04"
VERSION="26.04 LTS"
VERSION_CODENAME=resolute
ID=ubuntu
ID_LIKE=debian
HOME_URL="https://www.ubuntu.com/"
UBUNTU_CODENAME=resolute
LOGO=ubuntu-logo
`
	mint22 = `NAME="Linux Mint"
VERSION="22.1 (Xia)"
ID=linuxmint
ID_LIKE="ubuntu debian"
PRETTY_NAME="Linux Mint 22.1"
VERSION_ID="22.1"
VERSION_CODENAME=xia
UBUNTU_CODENAME=noble
`
	fedora43 = `NAME="Fedora Linux"
VERSION="43 (Workstation Edition)"
RELEASE_TYPE=stable
ID=fedora
VERSION_ID=43
PLATFORM_ID="platform:f43"
PRETTY_NAME="Fedora Linux 43 (Workstation Edition)"
ANSI_COLOR="0;38;2;60;110;180"
CPE_NAME="cpe:/o:fedoraproject:fedora:43"
VARIANT_ID=workstation
`
	arch = `NAME="Arch Linux"
PRETTY_NAME="Arch Linux"
ID=arch
BUILD_ID=rolling
ANSI_COLOR="38;2;23;147;209"
HOME_URL="https://archlinux.org/"
LOGO=archlinux-logo
`
	alpine = `NAME="Alpine Linux"
ID=alpine
VERSION_ID=3.22.2
PRETTY_NAME="Alpine Linux v3.22"
HOME_URL="https://alpinelinux.org/"
`
	tumbleweed = `NAME="openSUSE Tumbleweed"
# VERSION="20251120"
ID="opensuse-tumbleweed"
ID_LIKE="opensuse suse"
VERSION_ID="20251120"
PRETTY_NAME="openSUSE Tumbleweed"
CPE_NAME="cpe:/o:opensuse:tumbleweed:20251120"
`
)

func linuxWith(files map[string]string) *fakeMachine {
	return &fakeMachine{goos: "linux", goarch: "amd64", files: files, euid: 1000}
}

func TestDistroFixtures(t *testing.T) {
	cases := []struct {
		name, text string
		want       Distro
	}{
		{"debian 13", debian13, Distro{ID: "debian", VersionID: "13"}},
		{"ubuntu 26.04", ubuntu2604, Distro{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "26.04"}},
		{"mint", mint22, Distro{ID: "linuxmint", IDLike: []string{"ubuntu", "debian"}, VersionID: "22.1"}},
		{"fedora 43", fedora43, Distro{ID: "fedora", VersionID: "43"}},
		{"arch (rolling, no VERSION_ID)", arch, Distro{ID: "arch"}},
		{"alpine", alpine, Distro{ID: "alpine", VersionID: "3.22.2"}},
		{"opensuse tumbleweed", tumbleweed, Distro{ID: "opensuse-tumbleweed", IDLike: []string{"opensuse", "suse"}, VersionID: "20251120"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := linuxWith(map[string]string{etcOSRelease: c.text})
			m := detect(context.Background(), f.inputs())
			if !reflect.DeepEqual(m.Distro, c.want) {
				t.Fatalf("Distro = %#v, want %#v", m.Distro, c.want)
			}
			if m.WSL {
				t.Fatal("WSL without a kernel release file")
			}
			if len(m.Warnings) != 0 {
				t.Fatalf("warnings: %v", m.Warnings)
			}
		})
	}
}

func TestUsrLibFallback(t *testing.T) {
	f := linuxWith(map[string]string{usrLibOSRelease: arch})
	m := detect(context.Background(), f.inputs())
	if m.Distro.ID != "arch" {
		t.Fatalf("ID = %q, want arch from %s", m.Distro.ID, usrLibOSRelease)
	}
	if len(m.Warnings) != 0 {
		t.Fatalf("a missing /etc/os-release is not a warning: %v", m.Warnings)
	}
}

func TestEtcWinsNeverMerged(t *testing.T) {
	// /etc has no ID_LIKE and no VERSION_ID; nothing is taken from /usr/lib.
	f := linuxWith(map[string]string{
		etcOSRelease:    "ID=custom\n",
		usrLibOSRelease: ubuntu2604,
	})
	m := detect(context.Background(), f.inputs())
	want := Distro{ID: "custom"}
	if !reflect.DeepEqual(m.Distro, want) {
		t.Fatalf("Distro = %#v, want %#v", m.Distro, want)
	}
	for _, p := range f.reads {
		if p == usrLibOSRelease {
			t.Fatalf("%s read although %s exists", usrLibOSRelease, etcOSRelease)
		}
	}
}

func TestEtcWithoutIDIsLinux(t *testing.T) {
	f := linuxWith(map[string]string{etcOSRelease: "NAME=Something\n", usrLibOSRelease: debian13})
	if got := detect(context.Background(), f.inputs()).Distro; !reflect.DeepEqual(got, Distro{ID: "linux"}) {
		t.Fatalf("Distro = %#v", got)
	}
}

func TestUnreadableEtcFallsBackWithWarning(t *testing.T) {
	f := linuxWith(map[string]string{usrLibOSRelease: fedora43})
	f.fileErrs = map[string]error{etcOSRelease: errDenied}
	m := detect(context.Background(), f.inputs())
	if m.Distro.ID != "fedora" {
		t.Fatalf("ID = %q", m.Distro.ID)
	}
	if len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], etcOSRelease) {
		t.Fatalf("warnings = %v", m.Warnings)
	}
}

func TestNoOSRelease(t *testing.T) {
	f := linuxWith(nil)
	m := detect(context.Background(), f.inputs())
	if !reflect.DeepEqual(m.Distro, Distro{ID: "linux"}) {
		t.Fatalf("Distro = %#v", m.Distro)
	}
	if len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], "os-release") {
		t.Fatalf("warnings = %v", m.Warnings)
	}
}

func TestWSL(t *testing.T) {
	cases := []struct {
		name, release string
		want          bool
	}{
		{"wsl1", "4.4.0-19041-Microsoft\n", true},
		{"wsl2", "5.15.167.4-microsoft-standard-WSL2\n", true},
		{"upper case", "6.6.0-MICROSOFT-custom\n", true},
		{"plain linux", "6.12.48-1-lts\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := linuxWith(map[string]string{etcOSRelease: ubuntu2604, kernelOSRelease: c.release})
			m := detect(context.Background(), f.inputs())
			if m.WSL != c.want {
				t.Fatalf("WSL = %v, want %v", m.WSL, c.want)
			}
			if m.Distro.ID != "ubuntu" {
				t.Fatalf("ID = %q", m.Distro.ID)
			}
		})
	}
}

func TestWSLOnlyOnLinux(t *testing.T) {
	f := &fakeMachine{goos: "windows", goarch: "amd64",
		files: map[string]string{kernelOSRelease: "microsoft", etcOSRelease: ubuntu2604}}
	m := detect(context.Background(), f.inputs())
	if m.WSL || !reflect.DeepEqual(m.Distro, Distro{}) {
		t.Fatalf("non-linux machine got WSL=%v Distro=%#v", m.WSL, m.Distro)
	}
	if len(f.reads) != 0 {
		t.Fatalf("read files on windows: %v", f.reads)
	}
}

func TestParseOSReleaseQuoting(t *testing.T) {
	text := strings.Join([]string{
		`# comment`,
		`  `,
		`A=plain`,
		`B="double quoted"`,
		`C='single $HOME "x"'`,
		`D="esc \"q\" \$x \\ \` + "`" + `"`,
		`E=back\ slash`,
		`F="keeps \n as is"`,
		`G="unterminated`,
		`lower=ignored`,
		`no equals sign`,
		`H=first`,
		`H=last`,
		"I=crlf\r",
		`J=$(touch /tmp/x)`,
		`K=`,
	}, "\n")
	got := parseOSRelease(text)
	want := map[string]string{
		"A": "plain",
		"B": "double quoted",
		"C": `single $HOME "x"`,
		"D": "esc \"q\" $x \\ `",
		"E": "back slash",
		"F": `keeps \n as is`,
		"G": "unterminated",
		"H": "last",
		"I": "crlf",
		"J": "$(touch /tmp/x)",
		"K": "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestIDLowercased(t *testing.T) {
	f := linuxWith(map[string]string{etcOSRelease: "ID=Ubuntu\nID_LIKE=\"Debian\"\n"})
	got := detect(context.Background(), f.inputs()).Distro
	if !reflect.DeepEqual(got, Distro{ID: "ubuntu", IDLike: []string{"debian"}}) {
		t.Fatalf("Distro = %#v", got)
	}
}
