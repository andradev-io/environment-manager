//go:build windows

package service

import (
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// The Windows parser itself (CommandLineToArgvW) reads the task's /TR and the
// service's binPath= back as the binary, its arguments, --home and the home,
// through both layers: the command line exec.Command builds for schtasks or
// sc, and the line they store and start. Nothing runs: the lines are only
// built and parsed.
func TestWindowsCommandLinesDecodeWithCommandLineToArgv(t *testing.T) {
	homes := []string{winHome, `C:\Users\Jo Doe\trailing\`, `D:\`, `\\server\share\env mgr`, `C:\odd "name"\x`}
	for _, home := range homes {
		cfg := Config{Name: "envmgr-parent-serve", Role: RoleParent, BinaryPath: winBin, Args: []string{"parent", "serve"}, Home: home}
		want := []string{winBin, "parent", "serve", "--home", home}
		for tool, args := range map[string][]string{"schtasks": taskCreateArgs(cfg), "sc": serviceCreateArgs(cfg)} {
			// What schtasks or sc receives from exec.Command.
			outer, err := windows.DecomposeCommandLine(windows.ComposeCommandLine(append([]string{tool}, args...)))
			if err != nil {
				t.Fatalf("%s: %v", tool, err)
			}
			if !slices.Equal(outer[1:], args) {
				t.Fatalf("%s receives %q, want %q", tool, outer[1:], args)
			}
			// What the task or the service then runs.
			name := map[string]string{"schtasks": "/TR", "sc": "binPath="}[tool]
			line := flagValue(t, args, name)
			got, err := windows.DecomposeCommandLine(line)
			if err != nil {
				t.Fatalf("%s %s %s: %v", tool, name, line, err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s %s %s runs %q, want %q", tool, name, line, got, want)
			}
		}
	}
}
