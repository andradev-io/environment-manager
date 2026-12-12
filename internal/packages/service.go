// Package packages is the facade of envmgr's package planning (phase 4 plan,
// section 3.2): the `envmgr packages` commands, and later the setup wizard
// and `secrets install`, call Service.
//
// It only reads: the package file, the catalog, the dotfiles state and the
// machine (through platform detection, which reads files only). It never
// starts a process, never runs a package manager and writes nothing; the
// one exception is Adoption.Commit (envmgr packages adopt), which rewrites
// the package file after a person confirmed.
//
// Every lookup uses the cleaned environment (shell.CleanEnviron): the
// active envmgr profile, perhaps written by a parent machine, cannot choose
// the package manager, PATH, the envmgr home or the HOME and XDG variables
// used to find files.
package packages

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Request is what to plan (section 3.2).
type Request struct {
	// File is an explicit package file. Empty: the file is located (the
	// registered dotfiles repository, then the envmgr home) and trusted as
	// Private.
	File string
	// Groups and Names select what to plan; neither: every group.
	Groups, Names []string
	// Content is package file bytes that are not on disk (a fetched setup,
	// phase 7). It replaces the file: nothing is located or read for it. It
	// must come with Policy Public and an Origin of kind hub or url with a
	// Ref, and not with File, IgnoreFile or BuiltinOnly.
	Content []byte
	// Policy is the trust of an explicit File; the zero value is Public. A
	// command sets Private only for a local path the person typed.
	Policy pkgfile.Policy
	// Origin is where an explicit File (or Content) came from; the zero
	// value is unknown.
	Origin pkgfile.Origin
	// CatalogPath is a --catalog index (untrusted: the plan needs review).
	CatalogPath string
	// BuiltinOnly: only the built-in catalog (secrets install); an error
	// together with CatalogPath.
	BuiltinOnly bool
	// IgnoreFile: no package file is located or read; Names come from the
	// catalog alone (secrets install).
	IgnoreFile bool
	// Via: names only, use this manager (phase 5 secrets install --via).
	Via pkgid.Manager
	// Target simulates a machine (plan --target); nil detects this one.
	Target *Target
	// Bootstrap lets the plan install nix first, with apt, for packages
	// that need it (packages plan, packages install, the setup wizard).
	Bootstrap bool
}

// Service plans packages. The zero value plans for this machine with an
// empty environment; commands set Environ to os.Environ().
type Service struct {
	// HomeDir is the envmgr home (ENVMGR_HOME). Empty: EnvmgrHome(Environ).
	// It must be absolute (a relative one is an error wherever the home is
	// needed).
	HomeDir string
	// Environ is the process environment ("NAME=value"); it is cleaned of
	// the active profile before any use.
	Environ []string

	// Detect describes this machine; nil is platform.DetectSystem with the
	// cleaned environment.
	Detect func(context.Context) platform.Machine
	// Probe is the file access of manager detection; nil is
	// platform.OSProbe().
	Probe platform.Probe
	// Stat looks binaries up for presence (it must follow links); nil is
	// os.Stat.
	Stat func(string) (fs.FileInfo, error)
	// DetectManagers reports this machine's managers; nil is
	// platform.DetectManagers with Probe. A test seam (Go code only: no flag,
	// file or environment variable sets it) for the install engine's and the
	// commands' tests, which describe managers without faking their files.
	DetectManagers func(m platform.Machine, env []string) []platform.ManagerInfo

	// Test hooks: package file location and reading, dotfiles state.
	locate    func(explicit, dotfilesDir, home string) (pkgfile.Location, error)
	read      func(pkgfile.Location) ([]byte, error)
	readState func(goos, home string) dotfilesState
}

// Result is a plan with what the command shows around it.
type Result struct {
	Plan plan.Plan
	// Notes belong to the header (a default file that was ignored, why the
	// file counts as a repository file). Safe for a terminal.
	Notes []string
	// Warnings are for stderr: skipped catalog entries, what machine
	// detection could not read. Safe for a terminal.
	Warnings []string
}

// ErrRequest is matched by errors about a Request that a caller built
// wrongly (a programming error, not a user's).
var ErrRequest = errors.New("invalid package request")

func requestErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRequest, fmt.Sprintf(format, a...))
}

// Plan plans r for this machine (or r.Target) in mode m. The notes and
// warnings are those of PlanDetailed, notes first.
func (s *Service) Plan(ctx context.Context, r Request, m manager.Mode) (plan.Plan, []string, error) {
	res, err := s.PlanDetailed(ctx, r, m)
	if err != nil {
		return plan.Plan{}, nil, err
	}
	return res.Plan, append(append([]string(nil), res.Notes...), res.Warnings...), nil
}

// PlanDetailed plans r. It writes nothing, starts no process and does not
// modify r (Content included).
//
// Errors: a wrongly built Request matches ErrRequest; no package file to
// plan (none given or found, and no names) matches pkgfile.ErrNoFile; an
// invalid file matches pkgfile.ErrInvalid; an unknown group is the error of
// pkgfile.File.Select. Every error text is safe for a terminal.
func (s *Service) PlanDetailed(ctx context.Context, r Request, m manager.Mode) (Result, error) {
	res, _, err := s.planWithBasis(ctx, r, m)
	return res, err
}

// planWithBasis is PlanDetailed that also returns what plan.Build was given.
func (s *Service) planWithBasis(ctx context.Context, r Request, m manager.Mode) (Result, Basis, error) {
	if err := checkRequest(r); err != nil {
		return Result{}, Basis{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, Basis{}, err
	}
	env := shell.CleanEnviron(s.Environ)
	var res Result

	cat, local, warns, err := loadCatalog(r.CatalogPath)
	if err != nil {
		return Result{}, Basis{}, err
	}
	res.Warnings = append(res.Warnings, warns...)

	src, err := s.source(ctx, r, env)
	if err != nil {
		return Result{}, Basis{}, err
	}
	res.Notes = append(res.Notes, src.notes...)
	if err := ctx.Err(); err != nil {
		return Result{}, Basis{}, err
	}

	in := plan.Input{
		File:         src.file,
		Items:        src.items,
		Catalog:      cat,
		Mode:         m,
		LocalCatalog: local,
		FileOrigin:   src.origin,
		FilePath:     src.path,
		FileHash:     src.hash,
		RepoFile:     src.repoFile,
		Bootstrap:    r.Bootstrap,
	}
	mw, err := s.machine(ctx, r.Target, env, &in)
	if err != nil {
		return Result{}, Basis{}, err
	}
	res.Warnings = append(res.Warnings, mw...)
	p, err := plan.Build(in)
	if err != nil {
		return Result{}, Basis{}, err
	}
	res.Plan = p
	return res, Basis{Input: in, Env: env}, nil
}

// machine fills the machine side of in: the target, simulated (nothing
// detected, nothing present), or this machine as detected, with presence
// over the cleaned environment. It returns detection warnings.
func (s *Service) machine(ctx context.Context, t *Target, env []string, in *plan.Input) ([]string, error) {
	if t != nil {
		in.Machine = t.Machine
		in.Machine.Shells, in.Machine.Warnings = nil, nil
		in.Simulated = true
		in.Managers = simulatedManagers(in.Machine, t.Managers)
		in.Drivers = manager.Config{SystemRoot: simulatedSystemRoot}
		return nil, nil
	}
	in.Machine = s.detect(ctx, env)
	var warns []string
	for _, w := range in.Machine.Warnings {
		warns = append(warns, "machine: "+Safe(w))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.DetectManagers != nil {
		in.Managers = s.DetectManagers(in.Machine, append([]string(nil), env...))
	} else {
		in.Managers = platform.DetectManagers(in.Machine, env, s.probe())
	}
	in.Presence = newPresence(in.Machine, env, s.stat())
	in.Drivers = manager.Config{SystemRoot: systemRoot(in.Machine, env)}
	return warns, nil
}

// checkRequest refuses the combinations section 3.2 forbids.
func checkRequest(r Request) error {
	if r.BuiltinOnly && r.CatalogPath != "" {
		return requestErr("BuiltinOnly cannot be used with a catalog path")
	}
	if r.Content != nil {
		switch {
		case r.File != "":
			return requestErr("Content replaces the file: it cannot come with File")
		case r.IgnoreFile:
			return requestErr("Content cannot come with IgnoreFile")
		case r.BuiltinOnly:
			return requestErr("Content cannot come with BuiltinOnly")
		case r.Policy != pkgfile.Public:
			return requestErr("Content is fetched, so its policy must be Public")
		case r.Origin.Kind != pkgfile.OriginHub && r.Origin.Kind != pkgfile.OriginURL:
			return requestErr("Content needs an origin of kind hub or url, not %s", strconv.Quote(string(r.Origin.Kind)))
		case r.Origin.Ref == "":
			return requestErr("Content needs an origin with a ref")
		}
	}
	if r.IgnoreFile {
		switch {
		case r.File != "":
			return requestErr("IgnoreFile cannot come with File")
		case len(r.Groups) > 0:
			return requestErr("IgnoreFile plans names only, not groups")
		case len(r.Names) == 0:
			return requestErr("IgnoreFile needs names")
		}
	}
	if r.Via != "" {
		switch {
		case !pkgid.Known(r.Via):
			return requestErr("Via %s is not a manager", strconv.Quote(string(r.Via)))
		case len(r.Names) == 0 || len(r.Groups) > 0:
			return requestErr("Via applies to names only")
		}
	}
	if r.Target != nil && r.Target.Machine.OS == "" {
		return requestErr("a target needs an OS")
	}
	return nil
}

// source is the package file side of a plan.
type source struct {
	file     *pkgfile.File
	items    []pkgfile.Item
	origin   pkgfile.Origin
	path     string
	hash     string
	repoFile bool
	notes    []string
}

func (s *Service) source(ctx context.Context, r Request, env []string) (source, error) {
	switch {
	case r.Content != nil:
		// Fetched content: nothing on disk is located or read for it.
		f, err := pkgfile.Parse(r.Content, pkgfile.Public)
		if err != nil {
			return source{}, err
		}
		items, err := f.Select(r.Groups, r.Names)
		if err != nil {
			return source{}, err
		}
		if r.Via != "" {
			if items, err = setVia(items, r.Via); err != nil {
				return source{}, err
			}
		}
		return source{file: f, items: items, origin: r.Origin, hash: pkgfile.Hash(r.Content)}, nil
	case r.IgnoreFile:
		items, err := (*pkgfile.File)(nil).Select(nil, r.Names)
		if err != nil {
			return source{}, err
		}
		return source{items: applyVia(items, r.Via)}, nil
	}

	// Names come from the command line: refuse an invalid one before any
	// file is involved (so the error is not blamed on the file).
	if _, err := (*pkgfile.File)(nil).Select(nil, r.Names); err != nil {
		return source{}, err
	}
	namesOnly := r.File == "" && len(r.Names) > 0 && len(r.Groups) == 0
	goos := runtime.GOOS // the host's path rules: a simulated target changes only the plan
	home, err := s.home(env)
	if err != nil && r.File == "" {
		return source{}, err
	}
	st := s.state(goos, home)
	loc, data, err := s.find(r.File, home, st)
	if errors.Is(err, pkgfile.ErrNoFile) && namesOnly {
		// Names need no package file: catalog names work on their own.
		items, serr := (*pkgfile.File)(nil).Select(nil, r.Names)
		if serr != nil {
			return source{}, serr
		}
		return source{items: applyVia(items, r.Via)}, nil
	}
	if err != nil && namesOnly {
		// The file may map these names to other ids, so planning them from
		// the catalog alone could show something else than the file means.
		return source{}, fmt.Errorf("%w; package names are looked up in your package file first (it may map them to other ids), so envmgr does not plan them while that file cannot be used", err)
	}
	if err != nil {
		return source{}, err
	}
	if err := ctx.Err(); err != nil {
		return source{}, err
	}

	policy, origin := pkgfile.Private, loc.Origin
	if r.File != "" {
		policy, origin = r.Policy, r.Origin
	}
	f, err := pkgfile.Parse(data, policy)
	if err != nil {
		return source{}, inFile(loc.Path, err)
	}
	items, err := f.Select(r.Groups, r.Names)
	if err != nil {
		return source{}, inFile(loc.Path, err)
	}
	if r.Via != "" {
		if items, err = setVia(items, r.Via); err != nil {
			return source{}, inFile(loc.Path, err)
		}
	}
	if f.Origin != nil && origin.Kind != pkgfile.OriginHub && origin.Kind != pkgfile.OriginURL {
		// The file's own origin key names the setup (plan.Build fills Ref
		// and OwnerID from it); a local location says nothing about whose
		// setup it is. The path stays in FilePath.
		origin = pkgfile.Origin{}
	}
	out := source{file: f, items: items, origin: origin, path: loc.Path, hash: pkgfile.Hash(data)}
	for _, ig := range loc.Ignored {
		out.notes = append(out.notes, "ignored "+Safe(ig)+": the dotfiles repository's package file wins")
	}
	var note string
	out.repoFile, note = repoFile(loc.Path, r.File != "", st)
	if note != "" {
		out.notes = append(out.notes, "Package file "+note+".")
	}
	return out, nil
}

// inFile names the package file in an error about its content.
func inFile(path string, err error) error {
	return fmt.Errorf("package file %s: %w", Safe(path), err)
}

// find locates and reads the package file.
func (s *Service) find(explicit, home string, st dotfilesState) (pkgfile.Location, []byte, error) {
	locate, read := pkgfile.Locate, pkgfile.Read
	if s.locate != nil {
		locate = s.locate
	}
	if s.read != nil {
		read = s.read
	}
	var dotDir string
	if explicit == "" {
		if st.configErr != nil {
			// Its file would win: planning from the home file instead could
			// plan something else than the person expects.
			return pkgfile.Location{}, nil, fmt.Errorf("%v (or pass --file)", st.configErr)
		}
		if st.skipped != "" && home != "" {
			return pkgfile.Location{}, nil, fmt.Errorf("envmgr does not look for a package file by itself because %s; pass --file", st.skipped)
		}
		dotDir = st.repo
	}
	loc, err := locate(explicit, dotDir, home)
	if err != nil {
		return pkgfile.Location{}, nil, err
	}
	data, err := read(loc)
	if err != nil {
		return pkgfile.Location{}, nil, err
	}
	return loc, data, nil
}

func applyVia(items []pkgfile.Item, via pkgid.Manager) []pkgfile.Item {
	if via == "" {
		return items
	}
	for i := range items {
		items[i].Via = via
	}
	return items
}

// setVia sets via on named items; a file item that already says another
// via is an error (the file and the caller disagree).
func setVia(items []pkgfile.Item, via pkgid.Manager) ([]pkgfile.Item, error) {
	for i := range items {
		if items[i].Via != "" && items[i].Via != via {
			return nil, fmt.Errorf("package %s says via %s in the package file, not %s", strconv.Quote(items[i].Name), items[i].Via, via)
		}
		items[i].Via = via
	}
	return items, nil
}

func (s *Service) home(env []string) (string, error) {
	if s.HomeDir != "" {
		if !filepath.IsAbs(s.HomeDir) {
			return "", fmt.Errorf("the envmgr home %s is not an absolute path", Safe(s.HomeDir))
		}
		return s.HomeDir, nil
	}
	return envmgrHome(runtime.GOOS, env)
}

func (s *Service) state(goos, home string) dotfilesState {
	if s.readState != nil {
		return s.readState(goos, home)
	}
	return readDotfilesState(goos, home)
}

// detect describes this machine from the cleaned environment only, with no
// shell scan (platform.DetectSystem): no path from the environment is
// looked up.
func (s *Service) detect(ctx context.Context, env []string) platform.Machine {
	if s.Detect != nil {
		return s.Detect(ctx)
	}
	return platform.DetectSystem(ctx, env)
}

func (s *Service) probe() platform.Probe {
	if s.Probe != nil {
		return s.Probe
	}
	return platform.OSProbe()
}

func (s *Service) stat() func(string) (fs.FileInfo, error) {
	if s.Stat != nil {
		return s.Stat
	}
	return os.Stat
}

// systemRoot is %SystemRoot% of the cleaned environment on Windows (scoop
// needs Windows PowerShell's full path); "" elsewhere.
func systemRoot(m platform.Machine, env []string) string {
	if m.OS != "windows" {
		return ""
	}
	v, _ := execpath.System{GOOS: "windows"}.LookupEnv(env, "SystemRoot")
	return v
}

// Catalog returns the catalog a command reads: path's index (untrusted,
// with the warnings of the parts it skipped), else the built-in one.
func Catalog(path string) (c *catalog.Catalog, local bool, warnings []string, err error) {
	return loadCatalog(path)
}
