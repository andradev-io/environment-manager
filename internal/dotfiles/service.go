package dotfiles

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// ErrNoRepository is returned (wrapped) when no repository is given and none
// is registered.
var ErrNoRepository = errors.New("no dotfiles repository registered")

// Service is what `envmgr dotfiles` and the setup wizard call: which
// repository, its plan, clone, register, link and unlink. Link and Unlink hold
// the dotfiles lock (Store.Lock) while they write and save the record before
// and after each entry; every write goes through the Guard.
type Service struct {
	Store Store  // the state in ENVMGR_HOME
	Home  string // what ~, $HOME and $USERPROFILE mean in destinations (--home); "" = the user's home
	// RealHome is the user's real home, protected as well when Home names
	// another folder; "" = os.UserHomeDir().
	RealHome string
	Env      func(string) string // other variables in destinations; nil = os.Getenv
	Now      func() time.Time    // backup names; nil = time.Now
}

// HomeDir is what ~ means: Home made absolute, else the user's home.
func (s Service) HomeDir() (string, error) {
	if s.Home != "" {
		return filepath.Abs(s.Home)
	}
	return os.UserHomeDir()
}

// realHome is the user's real home, absolute; "" when unknown (then only
// HomeDir is protected).
func (s Service) realHome() string {
	h := s.RealHome
	if h == "" {
		h, _ = os.UserHomeDir()
	}
	if h == "" {
		return ""
	}
	if abs, err := filepath.Abs(h); err == nil {
		return abs
	}
	return h
}

// RepoDir returns the repository to work on: dir made absolute when given,
// else the registered one (an error wrapping ErrNoRepository when none is).
func (s Service) RepoDir(dir string) (string, error) {
	if dir != "" {
		return filepath.Abs(dir)
	}
	cfg, ok, err := s.Store.LoadConfig()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: run `envmgr dotfiles clone <source>` or `envmgr dotfiles register <dir>` (or pass --dir)", ErrNoRepository)
	}
	return cfg.Dir, nil
}

// Guard protects home and the user's real home, the repository (when known),
// ENVMGR_HOME and the tools folders.
func (s Service) Guard(repo, home string) Guard {
	return NewGuard(repo, home, s.realHome(), s.Store.Dir, runtime.GOOS, s.Env)
}

// Plan is a repository's manifest resolved against this machine.
type Plan struct {
	Repo    string
	Home    string
	Guard   Guard
	Items   []Item
	Applied Applied // the record the plan was made against
	// Manifest is the manifest the plan was made from, and Hash its
	// ManifestHash (what an approval covers).
	Manifest Manifest
	Hash     string

	approved         []ApprovedLink // the approved entries (approvalOf)
	approvalRecorded bool           // approved comes from dotfiles-approved.json for this repository

	// manifestSum is the sha256 (hex) of the manifest bytes the plan was
	// made from; the plan id covers it (the file is not read again).
	manifestSum string
}

// ErrManifestInvalid matches (errors.Is) Plan's error when the repository's
// manifest is missing, is not valid, or cannot be resolved for this machine
// (destinations inside each other, a destination that cannot be expanded).
// The message is the manifest error's own.
var ErrManifestInvalid = errors.New("the dotfiles manifest is missing or invalid")

// Plan loads the manifest of the repository (dir, else the registered one)
// and resolves every entry, marking the sensitive ones (Item.Sensitive) and
// the approved ones (Item.Approved). It writes nothing. A manifest error also
// matches ErrManifestInvalid.
func (s Service) Plan(dir string) (Plan, error) {
	repo, err := s.RepoDir(dir)
	if err != nil {
		return Plan{}, err
	}
	home, err := s.HomeDir()
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Repo: repo, Home: home, Guard: s.Guard(repo, home)}
	m, sum, err := loadManifest(repo)
	if err != nil {
		return p, &kindError{ErrManifestInvalid, err}
	}
	p.manifestSum = sum
	p.Manifest, p.Hash = m, ManifestHash(m)
	if p.Applied, err = s.Store.LoadApplied(); err != nil {
		return p, err
	}
	rec, ok, err := s.Store.LoadApproval()
	if err != nil {
		return p, err
	}
	p.Items, err = BuildPlan(m, runtime.GOOS, p.Guard, s.Env, p.Applied)
	if err != nil {
		return p, &kindError{ErrManifestInvalid, err}
	}
	markSensitive(p.Items, p.Guard.Home, p.Guard.RealHome, runtime.GOOS, s.Env)
	p.approved, p.approvalRecorded = approvalOf(rec, ok, repo, p.Items, p.Applied)
	markApproved(p.Items, p.approved)
	return p, nil
}

// InsideHome reports whether the real destination of it (its parents
// resolved) lies inside the resolved home of the guard, not at it. An entry
// that could not be located is not inside. The setup wizard's --yes --link
// links only such entries.
func (g Guard) InsideHome(it Item) bool {
	if !it.located || g.Home == "" {
		return false
	}
	home, err := resolve(g.Home)
	if err != nil {
		return false
	}
	return within(it.loc, home) && !within(home, it.loc)
}

// InPlace reports whether an entry needs nothing: linked, copied, or for
// another OS.
func (it Item) InPlace() bool {
	return it.State == StateOK || it.State == StateCopied || it.State == StateSkipped
}

// DefaultCloneDest is where Clone puts the repository when no folder is
// given: ~/dotfiles.
func (s Service) DefaultCloneDest() (string, error) {
	home, err := s.HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "dotfiles"), nil
}

// Clone runs git clone of source into dest ("" = DefaultCloneDest; it must be
// missing or empty) and registers it. git writes its output to out. The
// configuration is saved under the dotfiles lock; when it is held, the clone
// stays and is not registered (the error wraps ErrLocked).
func (s Service) Clone(ctx context.Context, source, dest string, out io.Writer, opt GitOptions) (Config, error) {
	var err error
	if dest == "" {
		dest, err = s.DefaultCloneDest()
	} else {
		dest, err = filepath.Abs(dest)
	}
	if err != nil {
		return Config{}, err
	}
	if IsRemoteHelper(source) {
		return Config{}, ErrRemoteHelper
	}
	if err := s.CheckRepoDir(dest); err != nil {
		return Config{}, err
	}
	if err := Clone(ctx, source, dest, out, opt); err != nil {
		return Config{}, err
	}
	cfg := Config{Dir: dest, Source: source}
	return cfg, s.saveConfig(cfg)
}

// CheckRepoDir refuses a folder for the repository (Clone, Register) that is
// a filesystem root, a home (Home or RealHome) or above one, or that is, is
// inside or contains ENVMGR_HOME or the envmgr tools folder: there, a
// repository's files would become envmgr's own state (a profile, say) or
// cover the home. The real path counts (links and junctions resolved,
// folders compared by identity). A folder inside home is fine. The error
// starts with "refused".
func (s Service) CheckRepoDir(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	home, err := s.HomeDir()
	if err != nil {
		return err
	}
	em := s.Store.Dir
	if em != "" {
		if em, err = filepath.Abs(em); err != nil {
			return err
		}
	}
	g := NewGuard("", home, s.realHome(), em, runtime.GOOS, s.Env)
	if filepath.Dir(abs) == abs {
		return fmt.Errorf("refused: the repository folder %s is a filesystem root; choose a folder inside your home", Printable(abs))
	}
	if err := checkNameText(abs); err != nil {
		return fmt.Errorf("refused: the repository folder %s: %w", Printable(abs), err)
	}
	// a link in it that leads to the network is not followed (a folder named
	// on a share, \\host\share\dots, is the user's choice and is allowed;
	// device and NT spellings are not)
	roots := []string{home, g.RealHome}
	if isUNCName(abs) {
		roots = append(roots, abs)
	}
	if err := CheckLinks(abs, AllowInside(roots...)); err != nil {
		return fmt.Errorf("refused: the repository folder %s: %w", Printable(abs), err)
	}
	if err := checkName(abs); err != nil {
		return fmt.Errorf("refused: the repository folder %s: %w", Printable(abs), err)
	}
	d, err := resolve(abs)
	if err != nil {
		return fmt.Errorf("refused: the repository folder %s: %w", Printable(abs), err)
	}
	if err := g.checkDest(d); err != nil {
		return fmt.Errorf("refused: the repository folder %s %w; choose a folder inside your home", Printable(abs), err)
	}
	return nil
}

// Register makes dir the registered repository after its manifest loads. A
// folder CheckRepoDir refuses is refused before anything is read in it.
func (s Service) Register(dir string) (Config, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Config{}, err
	}
	if err := s.CheckRepoDir(abs); err != nil {
		return Config{}, err
	}
	if _, err := LoadManifest(abs); err != nil {
		return Config{}, err
	}
	cfg := Config{Dir: abs}
	return cfg, s.saveConfig(cfg)
}

func (s Service) saveConfig(c Config) error {
	unlock, err := s.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return s.Store.SaveConfig(c)
}

// Pull runs git pull --ff-only in the repository (dir, else the registered
// one) and returns which one it was. It does not link and takes no lock (the
// remote executor holds Store.Lock around it).
//
// With opt.Hardened (a pull a parent started) it first checks the empty
// hooks folder and reads RepoState, and refuses, running nothing more, when
// the folder is not a work tree (ErrNotGit), git is missing (ErrGitMissing),
// the hooks folder is not empty (ErrHooksDirNotEmpty), the branch has no
// upstream (ErrNoUpstream) or tracked files changed (ErrRepoDirty); then a
// remote URL in remote-helper form (ErrRemoteHelperRemote), a remote's
// upload-pack program (ErrRemoteUploadPack, which matches
// ErrRemoteHelperRemote too) or a hook defined in git's configuration that
// git cannot be told to skip (ErrHookConfigured) refuses it, the hooks folder
// is checked again before the configuration query and before git pull, and
// every git run is hardened (GitOptions.Hardened). git's failures match
// ErrGitFailed, its deadline ErrGitTimeout.
func (s Service) Pull(ctx context.Context, dir string, out io.Writer, opt GitOptions) (string, error) {
	repo, err := s.RepoDir(dir)
	if err != nil {
		return "", err
	}
	opt.hooksDir = ""
	if opt.Hardened {
		st, hooks, err := s.repoState(ctx, repo, opt)
		if err != nil {
			return repo, err
		}
		if err := st.CheckPull(); err != nil {
			return repo, err
		}
		opt.hooksDir = hooks
	}
	var sources []string // the registered source is redacted in git's output too
	if cfg, ok, _ := s.Store.LoadConfig(); ok && samePath(cfg.Dir, repo) && cfg.Source != "" {
		sources = append(sources, cfg.Source)
	}
	return repo, pull(ctx, repo, out, opt, sources...)
}

// LinkOptions change what Link does.
type LinkOptions struct {
	Dir    string // the repository; "" = the registered one
	DryRun bool   // plan and report only; no lock, no write
	Copy   bool   // copy instead of symlink
	// Only, when set, picks the entries to act on; the others get no action
	// (they stay in Result.Plan.Items). It sees each entry as planned.
	Only func(Item) bool
	// ExpectPlan, when set, applies the plan only when its plan id (planid.go)
	// is this one: under the lock Link plans, makes the dry-run pass, computes
	// the id and compares; on a mismatch nothing is written and the error
	// wraps ErrPlanChanged, with the new plan, its dry-run actions and its id
	// in the result. It cannot be used with DryRun or Only, and must have
	// the form of a plan id (ValidPlanID).
	ExpectPlan string
	// WantPlanID computes LinkResult.PlanID (`envmgr dotfiles link --dry-run`,
	// the remote plan) from a dry-run pass before anything is written. A
	// plain Link computes no id and runs no git. It cannot be used with Only
	// (an id covers every entry).
	WantPlanID bool
	// HoldSensitive leaves every entry alone whose destination is sensitive
	// (Item.Sensitive) and not approved on this machine (Item.Approved): it
	// fails with ReasonNeedsApproval, in the dry run and the plan id too. It
	// is set for a link a parent asks for: a reviewed plan stands for --yes
	// there, and nothing a parent sends stands for --allow-sensitive.
	HoldSensitive bool
	// ExpectHash, when set, is the ManifestHash the caller reviewed: under
	// the lock, a manifest with another hash links nothing
	// (ErrManifestChanged).
	ExpectHash string
	// Approve records the entries acted on without an error as approved
	// (dotfiles-approved.json) once the run completes (not on DryRun, not
	// when it stopped early).
	Approve bool
}

// LinkResult is the plan Link made and what it did.
type LinkResult struct {
	Plan    Plan
	Actions []Action
	// PlanID is the plan id of Plan (64 lower-case hex), set only when
	// WantPlanID or ExpectPlan asked for it.
	PlanID string
}

// Failed counts the actions that failed.
func (r LinkResult) Failed() int { return failedCount(r.Actions) }

// Link plans the repository and links (or copies) every selected entry,
// backing up whatever is in the way. Unless DryRun it holds the dotfiles lock
// from before the plan (so the plan sees the current record) until the record
// is saved. Entries fail independently (see Actions); the error is for what
// stops the whole run: no repository, an invalid or refused manifest, the
// lock, saving the record, or ctx (a cancelled ctx starts no further entry,
// the result holds what was done, and the error wraps ctx.Err()).
//
// With WantPlanID or ExpectPlan, a dry-run pass over every entry comes
// first, on a copy of the record, and its plan id goes into the result (a
// failure to compute it stops the run before anything is written). With
// ExpectPlan, a different id stops the run there: the result holds the new
// plan, its dry-run actions and its id, the error wraps ErrPlanChanged, and
// nothing was written; the same id applies the plan under the same lock
// hold.
func (s Service) Link(ctx context.Context, opt LinkOptions) (LinkResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return LinkResult{}, err
	}
	if opt.ExpectPlan != "" && opt.DryRun {
		return LinkResult{}, errors.New("dotfiles: ExpectPlan cannot be used with DryRun")
	}
	wantID := opt.ExpectPlan != "" || opt.WantPlanID
	if wantID && opt.Only != nil {
		return LinkResult{}, errors.New("dotfiles: a plan id covers every entry; it cannot be used with Only")
	}
	if opt.ExpectPlan != "" && !ValidPlanID(opt.ExpectPlan) {
		return LinkResult{}, errors.New("dotfiles: the expected plan id is not a plan id (64 lower-case hex digits)")
	}
	if !opt.DryRun {
		unlock, err := s.Store.Lock()
		if err != nil {
			return LinkResult{}, err
		}
		defer unlock()
	}
	p, err := s.Plan(opt.Dir)
	res := LinkResult{Plan: p}
	if err != nil {
		return res, err
	}
	if opt.ExpectHash != "" && p.Hash != opt.ExpectHash {
		return res, ErrManifestChanged
	}
	items := p.Items
	if opt.Only != nil {
		items = nil
		for _, it := range p.Items {
			if opt.Only(it) {
				items = append(items, it)
			}
		}
	}
	if wantID {
		dry, id, err := s.dryRunID(ctx, p, opt)
		if err != nil {
			if opt.DryRun {
				res.Actions = dry
			}
			return res, err
		}
		res.PlanID = id
		if opt.DryRun {
			res.Actions = dry
			return res, nil
		}
		if opt.ExpectPlan != "" && id != opt.ExpectPlan {
			res.Actions = dry
			return res, fmt.Errorf("%w; review the new plan", ErrPlanChanged)
		}
	}
	applied := p.Applied
	o := Options{DryRun: opt.DryRun, Copy: opt.Copy, HoldSensitive: opt.HoldSensitive, Now: s.Now, Guard: p.Guard, ctx: ctx}
	if !opt.DryRun {
		o.Save = s.Store.SaveApplied
	}
	res.Actions = Apply(items, &applied, o)
	res.Plan.Applied = applied
	if !opt.DryRun {
		if err := s.Store.SaveApplied(applied); err != nil {
			return res, err
		}
	}
	if err := ctx.Err(); err != nil && len(res.Actions) < len(items) {
		return res, fmt.Errorf("stopped after %d of %d entries: %w", len(res.Actions), len(items), err)
	}
	if opt.Approve && !opt.DryRun {
		if err := s.approve(p, res.Actions); err != nil {
			return res, fmt.Errorf("the links were made, but their approval could not be saved: %w", err)
		}
	}
	return res, nil
}

// dryRunID makes the dry-run pass over every entry of p, on a copy of its
// record, and computes the plan id of p for it. A pass that ctx stopped
// before the last entry gives no id.
func (s Service) dryRunID(ctx context.Context, p Plan, opt LinkOptions) ([]Action, string, error) {
	rec := p.Applied.clone()
	dry := Apply(p.Items, &rec, Options{DryRun: true, Copy: opt.Copy, HoldSensitive: opt.HoldSensitive, Now: s.Now, Guard: p.Guard, ctx: ctx})
	if len(dry) < len(p.Items) {
		err := ctx.Err()
		if err == nil {
			err = errors.New("the dry run ended early")
		}
		return dry, "", fmt.Errorf("stopped after %d of %d entries, before anything was written: %w", len(dry), len(p.Items), err)
	}
	id, err := s.planID(ctx, p, dry, opt.Copy, runtime.GOOS)
	if err != nil {
		return dry, "", &PlanIDError{Err: err}
	}
	return dry, id, nil
}

// PlanIDError is Link's error when the dry-run pass went over every entry
// but the plan id could not be computed from it (WantPlanID or ExpectPlan):
// nothing was written, and a dry run's actions are complete. Err is the
// cause; errors.Is and errors.As see through it (ErrGitTimeout,
// ErrGitFailed, ErrHooksDirNotEmpty...).
type PlanIDError struct{ Err error }

func (e *PlanIDError) Error() string { return "computing the plan id: " + e.Err.Error() }
func (e *PlanIDError) Unwrap() error { return e.Err }

// clone is a deep copy of a.
func (a Applied) clone() Applied {
	if a.Links == nil {
		return Applied{}
	}
	out := Applied{Links: make([]AppliedLink, len(a.Links))}
	for i, l := range a.Links {
		l.Others = append([]string(nil), l.Others...)
		if l.Intent != nil {
			in := *l.Intent
			l.Intent = &in
		}
		out.Links[i] = l
	}
	return out
}

// UnlinkOptions change what Unlink does.
type UnlinkOptions struct {
	Dir       string // the repository, protected too; "" = the registered one (none is fine)
	DryRun    bool   // report only; no lock, no write
	NoRestore bool   // do not put the backups back
	Force     bool   // also remove copies
}

// UnlinkResult is what Unlink did; Recorded is how many destinations the
// record held (0: nothing to unlink).
type UnlinkResult struct {
	Recorded int
	Actions  []Action
}

// Failed counts the actions that failed.
func (r UnlinkResult) Failed() int { return failedCount(r.Actions) }

// Unlink removes what envmgr created and still matches the record and puts
// the backups back, under the dotfiles lock (unless DryRun). It works with no
// repository registered. The error is for what stops the whole run (the lock,
// reading or saving the record, ctx: see Link).
func (s Service) Unlink(ctx context.Context, opt UnlinkOptions) (UnlinkResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UnlinkResult{}, err
	}
	if !opt.DryRun {
		unlock, err := s.Store.Lock()
		if err != nil {
			return UnlinkResult{}, err
		}
		defer unlock()
	}
	applied, err := s.Store.LoadApplied()
	if err != nil {
		return UnlinkResult{}, err
	}
	res := UnlinkResult{Recorded: len(applied.Links)}
	if res.Recorded == 0 {
		return res, nil
	}
	home, err := s.HomeDir()
	if err != nil {
		return res, err
	}
	repo, _ := s.RepoDir(opt.Dir) // unlink also works with no repository registered
	res.Actions = Unlink(&applied, !opt.NoRestore, opt.Force, Options{DryRun: opt.DryRun, Guard: s.Guard(repo, home), ctx: ctx})
	if !opt.DryRun {
		if err := s.Store.SaveApplied(applied); err != nil {
			return res, err
		}
	}
	if err := ctx.Err(); err != nil && len(res.Actions) < res.Recorded {
		return res, fmt.Errorf("stopped after %d of %d entries: %w", len(res.Actions), res.Recorded, err)
	}
	return res, nil
}

func failedCount(acts []Action) int {
	n := 0
	for _, a := range acts {
		if a.Err != nil {
			n++
		}
	}
	return n
}
