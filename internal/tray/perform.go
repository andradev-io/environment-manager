package tray

import (
	"errors"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// Effects are what Perform may do. The selection is written through Selector;
// everything that starts a program or touches the OS goes through a func, so
// Perform runs on every OS and in tests. A nil func makes its action fail with
// an error (nil Quit does nothing).
//
// None of these reads a secret or starts gopass: the tray only writes the
// selection, and following shells resolve the profile in their own hook.
type Effects struct {
	Selector     *selected.Selector
	ApplyHosts   func(profile string) error // starts the elevated `envmgr hosts apply <profile>` (UAC prompt)
	OpenTUI      func() error
	OpenFolder   func() error
	SetAutostart func(enable bool) error
	Quit         func()
	// OpenPending opens the approval of a package request in a visible
	// console, as the person (OpenPendingApproval); never through the
	// elevated start ApplyHosts uses.
	OpenPending func(request string) error
}

// ErrSelectionChanged is returned by a retry when the selection on disk is not
// the one the menu showed (changed from the CLI since the last poll): it is
// left alone, and the next refresh shows it.
var ErrSelectionChanged = errors.New("the selection changed since the menu was drawn; nothing was retried")

// Perform carries out an action returned by React. ActNothing does nothing.
func Perform(act Action, fx Effects) error {
	switch act.Kind {
	case ActNothing:
		return nil
	case ActSelect:
		if fx.Selector == nil {
			return errNoEffect("select")
		}
		return fx.Selector.SetScoped(act.Profile, selected.Scopes{Env: act.Env, Hosts: act.Hosts})
	case ActClear:
		if fx.Selector == nil {
			return errNoEffect("clear")
		}
		return fx.Selector.Clear()
	case ActRetry:
		if fx.Selector == nil {
			return errNoEffect("retry")
		}
		cur, err := fx.Selector.Get()
		if err != nil {
			return err
		}
		if cur.Profile != act.Profile || cur.Env != act.Env || cur.Hosts != act.Hosts {
			return ErrSelectionChanged
		}
		// Same profile and scopes, new updatedAt: hooks see a change and
		// sync once more. SetScoped refuses a profile deleted meanwhile.
		return fx.Selector.SetScoped(act.Profile, selected.Scopes{Env: act.Env, Hosts: act.Hosts})
	case ActApplyHosts:
		if fx.ApplyHosts == nil {
			return errNoEffect("apply hosts")
		}
		return fx.ApplyHosts(act.Profile)
	case ActOpenTUI:
		if fx.OpenTUI == nil {
			return errNoEffect("open TUI")
		}
		return fx.OpenTUI()
	case ActOpenFolder:
		if fx.OpenFolder == nil {
			return errNoEffect("open folder")
		}
		return fx.OpenFolder()
	case ActSetAutostart:
		if fx.SetAutostart == nil {
			return errNoEffect("autostart")
		}
		return fx.SetAutostart(act.Enable)
	case ActQuit:
		if fx.Quit != nil {
			fx.Quit()
		}
		return nil
	case ActOpenPending:
		if !pkgrequest.ValidRequestID(act.Request) {
			return ErrInvalidRequest
		}
		if fx.OpenPending == nil {
			return errNoEffect("package request review")
		}
		return fx.OpenPending(act.Request)
	}
	return fmt.Errorf("tray: unknown action %d", act.Kind)
}

func errNoEffect(what string) error {
	return fmt.Errorf("tray: %s is not available", what)
}

// ErrInvalidRequest: the id is not a request id (32 lower-case hex digits),
// so no console was opened.
var ErrInvalidRequest = errors.New("tray: not a package request id; nothing was opened")

// Launcher is how the tray starts the approval console, injected so tests
// record it: Getenv and LookPath read the environment and PATH, Start starts
// a program that opens its own window (wt.exe) and Console a program in a new
// console window (CREATE_NEW_CONSOLE). Every program runs as the person; the
// tray never elevates an approval.
type Launcher struct {
	Getenv   func(key string) string
	LookPath func(file string) (string, error)
	Start    func(path string, args []string) error
	Console  func(path string, args []string) error
}

// OpenPendingApproval opens a visible console running `<exe> packages
// pending approve <id> --pause`, the way Open TUI opens one: a Windows
// Terminal tab (WTPendingArgs) only when ENVMGR_HOME is unset (wt may start
// the tab in an already running Windows Terminal without this process's
// environment) and wt.exe is found and starts; otherwise a new PowerShell
// console (PowerShellPendingCommand), which inherits ENVMGR_HOME. An id that
// is not a request id is refused before either helper is called.
func OpenPendingApproval(l Launcher, exe, id string) error {
	if !pkgrequest.ValidRequestID(id) {
		return ErrInvalidRequest
	}
	if l.Getenv == nil || l.LookPath == nil || l.Start == nil || l.Console == nil {
		return errNoEffect("package request review")
	}
	if l.Getenv("ENVMGR_HOME") == "" {
		if wt, err := l.LookPath("wt.exe"); err == nil {
			if err := l.Start(wt, WTPendingArgs(exe, id)); err == nil {
				return nil
			}
		}
	}
	ps, err := l.LookPath("powershell.exe")
	if err != nil {
		return err
	}
	return l.Console(ps, []string{"-NoLogo", "-Command", PowerShellPendingCommand(exe, id)})
}
