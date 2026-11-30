package dotfiles

import (
	"fmt"
	"runtime"
)

// The test helpers of fx_test.go reach the package API through here. (The
// regression tests were first run, failing, through an adapter to the API
// before the fix.)

const stateRefused = StateRefused

func (w world) guard() Guard {
	return NewGuard(w.repo, w.home, w.realHome, w.envmgr, runtime.GOOS, w.env)
}

func planWith(w world, m Manifest, a Applied) ([]Item, error) {
	return BuildPlan(m, runtime.GOOS, w.guard(), w.env, a)
}

func optsWith(w world, o Options) Options {
	o.Guard = w.guard()
	return o
}

func recordString(l AppliedLink) string { return fmt.Sprintf("%+v %+v", l, l.Intent) }
