// Package setup implements `envmgr setup`, the setup wizard: flags and
// wiring only. The wizard itself is internal/setup (runner, askers, report,
// lock) and internal/setup/steps (the steps); plan
// .claude/plans/phase-3-setup-wizard.md, sections 2, 9 and 11.1.
//
// Output: the --plan report is the only thing written to stdout; questions,
// previews, child output and the summary go to stderr. setup never prints
// shell code.
package setup

import (
	gocontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/prompt"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
	isetup "github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/setup/steps"
	"github.com/andradev-io/environment-manager/types/context"
)

type commandDefinition struct {
	cmd           *cobra.Command
	context       *context.EnvContext
	parentCommand *cobra.Command
	flags         flagValues
	deps          *deps // nil: production
}

// deps is everything a run takes from the process; tests replace parts.
type deps struct {
	stdin      *os.File
	terminal   func(in *os.File, errw io.Writer) bool
	machine    func(gocontext.Context) platform.Machine
	storeDir   func() (string, error)
	hookEnv    func() (hook.Env, error)
	hookParams func() (hook.Params, error)
	environ    func() []string
	userHome   func() (string, error) // the user's home: what ~ means without --home
	gopass     secretcheck.Gopass     // nil: the real gopass
	// findKey and saveKey reach the config-server API keys; nil: the OS
	// credential store (steps.Options.FindKey, SaveKey). Tests set both.
	findKey  func(ctx gocontext.Context, server, app, env string) (string, string, error)
	saveKey  func(server, app, env, key string) error
	realHome string           // "": os.UserHomeDir()
	now      func() time.Time // nil: time.Now
	signals  <-chan os.Signal // nil: the OS signals
	exit     func(int)        // nil: os.Exit
	// packages is the Packages step; nil: the real machine (its package
	// service over the run's envmgr home, and the real install engine).
	// Tests give it a fake service and engine host.
	packages *steps.Packages
}

func productionDeps() *deps {
	return &deps{
		stdin:      os.Stdin,
		terminal:   terminal,
		machine:    platform.Detect,
		storeDir:   profile.DefaultDir,
		hookEnv:    hook.CurrentEnv,
		hookParams: hook.CurrentParams,
		environ:    os.Environ,
		userHome:   os.UserHomeDir,
	}
}

const long = `Set up this machine with what envmgr already does: check the machine,
clone or register your dotfiles repository, install the groups of your
package file (.envmgr.packages.yaml), set up a gopass store (gopass does it,
on this terminal), link the files, create profiles (a variable, a
config-server source with its API key, a gopass reference), and add the shell
hook so open shells follow ` + "`envmgr select`" + `.

Every run looks at the real state again, and a step that is already done is
left alone, so it is safe to run again.

  envmgr setup                      guided: shows each change and asks first
  envmgr setup --plan               report only (on stdout); writes nothing
  envmgr setup --step hook          only these steps (repeatable)
  envmgr setup --skip link          all but these steps (repeatable)
  envmgr setup --yes --dotfiles <git url or folder> --link --hook powershell,bash
  envmgr setup --yes --step packages --groups base

Steps: check, dotfiles, packages, secrets, link, profiles, hook.

--yes never asks: it does only what a flag asked for and loses nothing
(--link links only missing entries inside your home and backs up nothing)
and lists the rest. It installs packages only for the groups named with
--groups, never from someone else's package file (one with an origin line),
and from your dotfiles repository's file only what a person approved on this
machine before (a repository registered in the same run installs nothing).
--yes never accepts a licence or a repository key by itself: that needs
--accept-agreements or --accept-repo-keys. No flag creates profiles, sets up
a store or stores keys: an API key is only ever read from a hidden prompt.

Exit codes: 0 done (or nothing to do), 1 a step failed, 2 refused before
doing anything (bad flags, no terminal, run through sudo, another setup
running), 3 something needs a person (listed), 130 interrupted.`

// CreateCommand creates `envmgr setup` and attaches it to parentCommand.
func CreateCommand(context *context.EnvContext, parentCommand *cobra.Command) *cobra.Command {
	c := commandDefinition{context: context, parentCommand: parentCommand}
	return c.createCommandDefinition()
}

func (c *commandDefinition) createCommandDefinition() *cobra.Command {
	command := &cobra.Command{
		Use:           "setup",
		Short:         "Set up this machine: dotfiles, packages, gopass store, links, profiles and the shell hook (asks before each change)",
		Long:          long,
		Args:          refusedArgs(cobra.NoArgs),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          c.runCommand,
	}
	command.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return exitcode.New(exitcode.Refused, fmt.Errorf("%w (see envmgr setup --help)", err))
	})
	c.cmd = command
	c.defineFlags()
	helpers.CobraHelper.AddCommandToParent(command, c.parentCommand)
	return command
}

// refusedArgs turns an argument error into exit code 2.
func refusedArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return exitcode.New(exitcode.Refused, fmt.Errorf("%w (see envmgr setup --help)", err))
		}
		return nil
	}
}

func (c *commandDefinition) defineFlags() {
	f := c.cmd.Flags()
	v := &c.flags
	f.BoolVar(&v.plan, flagPlan, false, "detect and print what would happen (stdout); never asks, never writes; wins over --yes")
	f.StringSliceVar(&v.steps, flagStep, nil, "run only this step (repeatable): check, dotfiles, packages, secrets, link, profiles, hook")
	f.StringSliceVar(&v.skips, flagSkip, nil, "leave this step out (repeatable); not together with --step")
	f.BoolVar(&v.yes, flagYes, false, "unattended: never ask; do only what the flags ask for and list the rest")
	f.StringVar(&v.dotfiles, flagDotfiles, "", "dotfiles repository: an existing folder is registered, anything else is cloned")
	f.StringVar(&v.dotfilesDir, flagDotfilesDir, "", "where a clone goes (default ~/dotfiles)")
	f.BoolVar(&v.link, flagLink, false, "allow linking the dotfiles under --yes")
	f.BoolVar(&v.copy, flagCopy, false, "like --link, but copy instead of symlinking")
	f.StringVar(&v.hook, flagHook, "", "shells to add the hook to: comma list of powershell,bash,zsh,fish")
	f.StringVar(&v.home, flagHome, "", "what ~ means for dotfiles (default: your home); does not move shell profile files")
	f.BoolVar(&v.allowElevated, flagAllowElevated, false, "Windows: let --yes act in an elevated (administrator) process; no effect elsewhere")
	f.StringSliceVar(&v.groups, flagGroups, nil, "packages: install these groups of the package file (comma list, repeatable); --yes installs packages only with it")
	f.StringVar(&v.from, flagFrom, "", "packages: use this package file on this machine (default: the dotfiles repository's, else the envmgr home's)")
	f.BoolVar(&v.acceptAgreements, flagAgreements, false, "packages: let winget and choco accept package licences and agreements for you")
	f.BoolVar(&v.acceptRepoKeys, flagRepoKeys, false, "packages: let dnf and pacman answer yes, which may accept a repository signing key")
}

func (c *commandDefinition) runCommand(cmd *cobra.Command, _ []string) error {
	req, err := parseFlags(c.flags, cmd.Flags().Changed)
	if err != nil {
		return err
	}
	d := c.deps
	if d == nil {
		d = productionDeps()
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = gocontext.Background()
	}
	return run(ctx, req, d, cmd.OutOrStdout(), cmd.ErrOrStderr())
}

// run builds the wizard's environment and runs it. It returns nil for exit
// code 0, else an *exitcode.Error. Everything before setup.Run only reads.
func run(ctx gocontext.Context, req request, d *deps, stdout, stderr io.Writer) error {
	// --from someone else's file with --yes: refused before any step.
	if err := checkFromFile(req); err != nil {
		return err
	}
	// Without this binary's path the hook step is blocked (it says why); the
	// other steps still run.
	params, _ := d.hookParams()
	pkgStep := d.packages
	if pkgStep == nil {
		pkgStep = &steps.Packages{}
	}
	// The secrets step's gopass install shares the Packages step's service and
	// engine host (and so its install lock file and its test fakes).
	all := append(steps.New(steps.Options{Hook: params, RealHome: d.realHome, Now: d.now, FindKey: d.findKey, SaveKey: d.saveKey,
		GopassInstaller: steps.NewGopassInstaller(pkgStep)}), pkgStep)
	reg, err := isetup.NewRegistry(all...)
	if err != nil {
		return exitcode.New(exitcode.Failed, err)
	}
	selected, err := reg.Select(req.only, req.skip)
	if err != nil {
		// An unknown id was refused by parseFlags; this is a declared id
		// with no step in this version.
		return exitcode.New(exitcode.Refused, err)
	}

	dir, err := d.storeDir()
	if err != nil {
		return exitcode.New(exitcode.Failed, fmt.Errorf("cannot find the envmgr home folder: %w", err))
	}
	home, err := dotfilesHome(req.home, d.userHome)
	if err != nil {
		return exitcode.New(exitcode.Failed, err)
	}
	hookEnv, err := d.hookEnv()
	if err != nil {
		return exitcode.New(exitcode.Failed, fmt.Errorf("cannot find your home folder: %w", err))
	}
	environ := d.environ()

	env := &isetup.Env{
		Machine:       d.machine(ctx),
		Home:          home,
		Store:         &profile.Store{Dir: dir},
		HookEnv:       hookEnv,
		Environ:       environ,
		Inputs:        isetup.Inputs{Answers: req.answers, Packages: req.packages, AcceptAgreements: req.acceptAgreements, AcceptRepoKeys: req.acceptRepoKeys},
		Unattended:    req.yes,
		PlanOnly:      req.plan,
		AllowElevated: req.allowElevated,
		Secrets:       secretcheck.Env{Gopass: d.gopass, Environ: environ},
		Explicit:      req.explicit,
	}
	// One line reader of stdin for the whole run: the questions and the
	// hidden API key prompt read through it, so no byte is lost or read
	// twice between them. Where echo cannot be turned off (not a terminal,
	// mintty, Git Bash) the hidden prompt reads nothing and the question
	// needs a person. A second Ctrl-C exits at once: echo is put back first.
	input := prompt.NewReader(d.stdin)
	hidden := prompt.NewSecretReader(input, stderr)
	hidden.Indent = "  "
	opts := isetup.Options{
		Steps:      selected,
		Env:        env,
		In:         d.stdin,
		Out:        stdout,
		Err:        stderr,
		Terminal:   d.terminal(d.stdin, stderr),
		Input:      input,
		Secret:     hidden,
		Signals:    d.signals,
		Exit:       d.exit,
		BeforeExit: hidden.Restore,
	}
	_, err = isetup.Run(ctx, opts)
	return err
}

// dotfilesHome is what ~ means for the dotfiles steps (setup.Env.Home):
// --home made absolute, else the user's home. Always an absolute path, so a
// "~/x" given by flag or typed at a prompt never becomes a folder named "~"
// in the current directory. The steps add --home to the commands they print
// only when it differs from the real home.
func dotfilesHome(flag string, userHome func() (string, error)) (string, error) {
	h := flag
	if h == "" {
		var err error
		if h, err = userHome(); err != nil || h == "" {
			if err == nil {
				err = errors.New("it is empty")
			}
			return "", fmt.Errorf("cannot find your home folder (what ~ means for dotfiles): %w; give it with --home", err)
		}
	}
	abs, err := filepath.Abs(h)
	if err != nil {
		return "", fmt.Errorf("--home %s: %w", h, err)
	}
	return abs, nil
}

// terminal: stdin and stderr are both terminals (questions are read from
// stdin and shown on stderr). stdout does not matter: only --plan writes it.
func terminal(in *os.File, errw io.Writer) bool {
	f, ok := errw.(*os.File)
	return ok && prompt.IsTerminal(in) && prompt.IsTerminal(f)
}
