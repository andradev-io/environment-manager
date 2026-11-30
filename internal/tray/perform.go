package tray

import (
	"errors"
	"fmt"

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
	}
	return fmt.Errorf("tray: unknown action %d", act.Kind)
}

func errNoEffect(what string) error {
	return fmt.Errorf("tray: %s is not available", what)
}
