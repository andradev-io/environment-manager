package agent

// An agent started as administrator (Windows) keeps those rights only for the
// hosts file: this process starts the agent itself with the user's normal
// rights and stays as its hosts helper (remote.ServeHosts). So one machine can
// offer hosts edits, dotfiles and package requests, and git and the dotfiles
// links never run as administrator.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/lowrights"
	"github.com/andradev-io/environment-manager/internal/profile"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/service"
	"github.com/spf13/cobra"
)

// helperFlag marks the `agent run` that runSplit starts: its stdin and stdout
// lead to the hosts helper. Its value says whether the helper can write the
// hosts file.
const (
	helperFlag     = "hosts-helper"
	helperEdits    = "edits"
	helperReadOnly = "read-only"
)

// Seams (tests replace them, so none starts a program).
var (
	canDrop    = lowrights.Available
	lowCommand = lowrights.Command
)

// agentPrivileged reports whether an agent started by this process would keep
// administrator (or root) rights, and so refuse dotfiles and package jobs.
func agentPrivileged() bool { return detectPrivileged() && !canDrop() }

// runSplit starts the agent of binding b with normal rights and edits the
// hosts file for it until it ends. ran is false when there are no rights to
// drop (err nil) or they could not be dropped (err says why): the caller then
// runs the agent itself.
func runSplit(cmd *cobra.Command, b *remote.Binding, background bool) (ran bool, err error) {
	if !canDrop() {
		return false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	home, err := service.HomeFromEnv()
	if err != nil {
		return false, err
	}
	store, err := profile.NewStore()
	if err != nil {
		return false, err
	}
	hostsFile, _ := hosts.ResolvePath("")
	args := []string{"agent", "run", "--" + helperFlag, helperReadOnly}
	if canEditHosts(hostsFile) {
		args[3] = helperEdits
	}
	if background {
		args = append(args, "--"+backgroundFlag)
	}
	if home != "" {
		args = append(args, "--"+service.HomeFlag, home)
	}
	child, started, err := lowCommand(exe, args...)
	if err != nil {
		return false, err
	}
	defer started()
	if !background { // a background agent writes its own log
		child.Stderr = cmd.ErrOrStderr()
	}
	in, err := child.StdinPipe()
	if err != nil {
		return false, err
	}
	out, err := child.StdoutPipe()
	if err != nil {
		return false, err
	}
	// Ctrl+C and a closed window reach the agent too: it stops, and then this
	// process ends.
	caught := make(chan os.Signal, 1)
	signalNotify(caught, stopSignals...)
	defer signalStop(caught)
	if err := child.Start(); err != nil {
		return false, err
	}
	if err := remote.ServeHosts(out, in, remote.Target{Store: store, Role: b.Role, Caps: b.Caps, HostsFile: hostsFile}); err != nil {
		_ = in.Close() // no more edits; the agent goes on and says so
		_, _ = io.Copy(io.Discard, out)
	}
	err = child.Wait()
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		return true, exitcode.New(ended.ExitCode(), nil) // the agent said why
	}
	return true, err
}

// noteKeptRights says why the agent runs as administrator after all.
func noteKeptRights(w io.Writer, err error) {
	if err != nil {
		fmt.Fprintf(w, "the administrator rights could not be dropped (%v), so this agent refuses dotfiles and package jobs\n", err)
	}
}

// canEditHosts reports whether this process may write the hosts file at path.
// It opens the file and writes nothing. A missing file counts as no.
func canEditHosts(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// hostsOffHint is what a person does about an agent that may edit the hosts
// file but cannot write it.
const hostsOffHint = "this agent cannot write the hosts file; to allow it, run `envmgr agent start` from an administrator terminal (Windows), or `envmgr agent stop` and then `envmgr agent run` with sudo (Linux and macOS)"
