// Package steps holds the steps of the setup wizard (`envmgr setup`), one
// file per step: check, dotfiles, secrets, link, profiles and hook. They
// implement setup.Step on top of the same functions the commands use
// (dotfiles.Service, hook.Inspect/ApplyChange, secretcheck.Check,
// configsrc.FindKeyContext); no step runs a cobra command or a child envmgr.
//
// This is the first stage of plan .claude/plans/phase-3-setup-wizard.md
// section 11.1: check, dotfiles, link and hook are full steps; secrets and
// profiles only report what Detect found and the command to run: they ask
// nothing and write nothing.
//
// Flags reach the steps only through setup.Env.Inputs.Answers, keyed by the
// Question.ID they answer (the Answer* constants). A step consults the answer
// before it would ask, in every mode, so an answer given on the command line
// is never asked again; under --yes a question without an answer is never
// guessed at.
package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// Question ids that a command-line flag answers (setup.Env.Inputs.Answers).
const (
	// AnswerDotfilesSource is --dotfiles: an existing folder is registered,
	// anything else is cloned.
	AnswerDotfilesSource = "dotfiles.source"
	// AnswerDotfilesDir is --dotfiles-dir: where a clone goes (default
	// ~/dotfiles).
	AnswerDotfilesDir = "dotfiles.dir"
	// AnswerLinkMode is --link ("symlink") or --copy ("copy"). Without it,
	// --yes links nothing.
	AnswerLinkMode = "link.mode"
	// AnswerHookShells is --hook: a comma list of powershell, bash, zsh, fish.
	AnswerHookShells = "hook.shells"
)

// Values of AnswerLinkMode.
const (
	LinkModeSymlink = "symlink"
	LinkModeCopy    = "copy"
)

// Other question ids (asked of a person; no flag answers them).
const (
	qDotfilesAction  = "dotfiles.action"  // menu: clone, use a folder, skip
	qDotfilesRepair  = "dotfiles.repair"  // menu: registered folder gone, or an unregistered checkout found
	qDotfilesConfirm = "dotfiles.confirm" // confirmation; --yes answers it when --dotfiles was given
	qDotfilesDone    = "dotfiles.done"    // menu: --step dotfiles on a registered repository (pull or change)
	qLinkConfirm     = "link.confirm"     // confirmation; --yes answers it when --link/--copy was given and nothing is backed up
	qHookInRepo      = "hook.inrepo"      // menu: a profile file lies inside the dotfiles repository
	qHookPolicy      = "hook.policy"      // confirmation: Windows PowerShell 5.1 policy blocks profile scripts
	qHookConfirm     = "hook.confirm"     // confirmation; --yes answers it when --hook was given
)

// GopassInstaller is the extension point of phase 5: an install offer for
// gopass. Nil in phase 3.
type GopassInstaller interface {
	Prepare(ctx context.Context, env *setup.Env, ask setup.Asker) (setup.Operation, error)
}

// Options configure the steps; the setup command fills them.
type Options struct {
	// Hook holds the values the hook block embeds: Exe (this binary, its
	// symlinks resolved) and DefaultSelection. The command passes
	// hook.CurrentParams(). An empty Exe blocks the hook step.
	Hook hook.Params
	// RealHome is the user's real home, protected by the dotfiles guard as
	// well when Env.Home names another folder (--home); "" = os.UserHomeDir().
	RealHome string
	// Now gives backup timestamps; nil = time.Now.
	Now func() time.Time
	// GopassInstaller is set by phase 5; nil in phase 3.
	GopassInstaller GopassInstaller
}

// deps is what the steps share: the options and the system probes.
type deps struct {
	o   Options
	sys *system
	// findKey looks up a config-server API key (configsrc.FindKeyContext).
	findKey func(ctx context.Context, server, app, env string) (string, string, error)
}

func newDeps(o Options) *deps {
	return &deps{o: o, sys: realSystem(), findKey: configsrc.FindKeyContext}
}

func (d *deps) now() time.Time {
	if d.o.Now != nil {
		return d.o.Now()
	}
	return time.Now()
}

// New returns every step of this phase, in run order. The command builds the
// registry from them: setup.NewRegistry(steps.New(opts)...).
func New(o Options) []setup.Step {
	return newSteps(newDeps(o))
}

func newSteps(d *deps) []setup.Step {
	return []setup.Step{
		&Check{d: d},
		&Dotfiles{d: d},
		&Secrets{Install: d.o.GopassInstaller, d: d},
		&Link{d: d},
		&Profiles{d: d},
		&Hook{d: d},
	}
}

// answer returns the flag answer for id.
func answer(env *setup.Env, id string) (string, bool) {
	if env == nil || env.Inputs.Answers == nil {
		return "", false
	}
	v, ok := env.Inputs.Answers[id]
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

// lookupEnv reads key from environ (the last entry wins; names compare the
// way the OS does).
func lookupEnv(environ []string, key string) (string, bool) {
	v, found := "", false
	for _, kv := range environ {
		k, val, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == key || (runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			v, found = val, true
		}
	}
	return v, found
}

// getenv is a lookup in env.Environ, or os.Getenv when Environ is nil.
func getenv(env *setup.Env) func(string) string {
	if env.Environ == nil {
		return os.Getenv
	}
	environ := env.Environ
	return func(k string) string { v, _ := lookupEnv(environ, k); return v }
}

// service is the dotfiles service for this run.
func (d *deps) service(env *setup.Env) dotfiles.Service {
	dir := ""
	if env.Store != nil {
		dir = env.Store.Dir
	}
	var lookup func(string) string
	if env.Environ != nil {
		lookup = getenv(env)
	}
	return dotfiles.Service{Store: dotfiles.Store{Dir: dir}, Home: env.Home, RealHome: d.o.RealHome, Env: lookup, Now: d.o.Now}
}

// homeArgs is the --home flag of an equivalent dotfiles command when Env.Home
// is not the user's real home.
func (d *deps) homeArgs(env *setup.Env) []string {
	if env.Home == "" {
		return nil
	}
	real := d.o.RealHome
	if real == "" {
		real, _ = os.UserHomeDir()
	}
	if real != "" && samePath(absPath(real), absPath(env.Home)) {
		return nil
	}
	return []string{"--home", env.Home}
}

// redact hides credentials in a clone source before it is shown anywhere
// (dotfiles.RedactSource fails closed; setup.FormatCommand's RedactURL only
// handles scheme://user@ forms).
func redact(source string) string { return dotfiles.RedactSource(source) }

// redactErr replaces the source inside an error text with its redacted form.
func redactErr(err error, source string) error {
	if err == nil || source == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, source) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, source, redact(source)))
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// samePath compares two paths the way the OS does.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// within reports whether p is dir or lies inside it (lexically, cleaned).
func within(p, dir string) bool {
	if p == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.VolumeName(p), filepath.VolumeName(dir)) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// homeShort shows p with the home folder as ~ (display only).
func homeShort(p, home string) string {
	if home == "" || !within(p, home) {
		return p
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == "." {
		return "~"
	}
	return "~" + string(filepath.Separator) + rel
}

// skipf is a setup.ErrSkip with a reason the summary shows. Its text is the
// reason alone: the runner already prints the word "skipped" before it.
func skipf(format string, a ...any) error {
	return &skipError{reason: fmt.Sprintf(format, a...)}
}

type skipError struct{ reason string }

func (e *skipError) Error() string { return e.reason }
func (e *skipError) Unwrap() error { return setup.ErrSkip }

// elevated: everything this process does runs with administrator or root
// rights, so every action is marked.
func elevated(env *setup.Env) bool { return env.ProcessElevated() }

// printable escapes text from files, repositories and tools that the steps
// print themselves (the runner escapes what it prints).
func printable(s string) string { return dotfiles.Printable(s) }

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
