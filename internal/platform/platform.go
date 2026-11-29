// Package platform describes the machine envmgr runs on: OS and arch, the
// Linux distribution (from os-release), WSL, privilege and the shells found.
//
// Detection only reads files, environment variables and the process token. It
// never runs a program, never elevates and never writes anything. Every input
// goes through the unexported inputs struct so tests can simulate any machine.
//
// Phase 4 extends this package with package-manager detection (managers*.go);
// Machine itself gets no manager field.
package platform

import (
	"context"
	"io"
	"io/fs"
	"os"
	"runtime"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// Machine is what Detect found. A simulated machine (phase 4 --target) has
// empty Shells and Warnings.
type Machine struct {
	OS, Arch  string // GOOS, GOARCH of this binary
	Distro    Distro // zero unless OS is linux
	WSL       bool
	Privilege Privilege
	Shells    []Shell  // empty in a simulated machine (phase 4 --target)
	Warnings  []string // what could not be read
}

// Distro is the part of os-release envmgr uses.
type Distro struct {
	ID        string   // os-release ID; "linux" when absent
	IDLike    []string // closest first
	VersionID string   // may be empty (rolling distributions)
}

// Privilege is the rights the current process holds.
type Privilege struct {
	Root     bool   // unix: effective uid 0
	SudoUser string // SUDO_USER when Root
	Elevated bool   // windows: elevated token
}

// Shell is one shell found on the machine.
type Shell struct {
	Kind    shell.Kind
	Variant string // "windows-powershell", "pwsh", "git-bash" or ""
	Path    string
}

// Detect describes this machine. It never fails (what cannot be read is a
// warning) and changes nothing. A cancelled ctx skips the remaining probes.
func Detect(ctx context.Context) Machine { return detect(ctx, realInputs()) }

// inputs is everything detection reads; tests replace each field.
type inputs struct {
	goos, goarch string
	readFile     func(path string) ([]byte, error)
	stat         func(path string) (fs.FileInfo, error) // follows symlinks
	getenv       func(key string) string
	euid         func() int
	elevated     func() bool // windows: elevated token
}

// maxReadSize caps the files detection reads (os-release, osrelease).
const maxReadSize = 64 << 10

func realInputs() inputs {
	return inputs{
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
		readFile: readLimited,
		stat:     os.Stat,
		getenv:   os.Getenv,
		euid:     os.Geteuid,
		elevated: processElevated,
	}
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxReadSize))
}

func detect(ctx context.Context, in inputs) Machine {
	m := Machine{OS: in.goos, Arch: in.goarch}
	if in.goos == "linux" {
		var warn []string
		m.Distro, warn = readDistro(in.readFile)
		m.Warnings = append(m.Warnings, warn...)
		m.WSL, warn = isWSL(in.readFile)
		m.Warnings = append(m.Warnings, warn...)
	}
	m.Privilege = detectPrivilege(in)
	if ctx.Err() != nil {
		m.Warnings = append(m.Warnings, "shell detection skipped: "+ctx.Err().Error())
		return m
	}
	m.Shells = detectShells(in, m.WSL)
	return m
}

func detectPrivilege(in inputs) Privilege {
	var p Privilege
	if in.goos == "windows" {
		p.Elevated = in.elevated()
		return p
	}
	if in.euid() == 0 {
		p.Root = true
		p.SudoUser = in.getenv("SUDO_USER")
	}
	return p
}
