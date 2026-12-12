package packages

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/spf13/cobra"
)

type planFlags struct {
	groups                     []string
	file, catalog, target, mgr string
	json                       bool
}

const planLong = `Show what this machine would install, and how, without running anything.

With no names and no --group, every group of the package file is planned.
Names need no package file: catalog names work on their own; when a package
file is found, a name is looked up in it first (so its mappings apply).

The package file is --file, else .envmgr.packages.yaml in the registered
dotfiles repository, else in the envmgr home. A file you name with --file
or that envmgr finds there is trusted as yours, unless it carries an origin
line (a copy of someone else's setup; see envmgr packages adopt).

--target simulates another machine: nothing is detected and nothing is
present, and --managers lists the managers it has (default: the
distribution's own manager on linux, brew on darwin, winget on windows).
--managers is only for --target: on this machine managers are detected.

"present" means only that one of the package's programs was found on PATH.

Exit codes: 0 plan shown (manual and blocked entries included), 1 invalid
file or catalog, unknown group or package name, 2 bad flags.`

func (c *commandDefinition) planCommand() {
	var v planFlags
	cmd := leaf(c.cmd, "plan [name...]", "Show what would be installed and how (runs nothing)", planLong, cobra.ArbitraryArgs,
		func(cmd *cobra.Command, args []string) error { return c.runPlan(cmd, args, v) })
	f := cmd.Flags()
	f.StringArrayVar(&v.groups, "group", nil, "plan this group of the package file (repeatable)")
	f.StringVar(&v.file, "file", "", "package file (default: the dotfiles repository's, else the envmgr home's)")
	f.StringVar(&v.catalog, "catalog", "", "use this catalog index instead of the built-in one (untrusted; for testing)")
	f.StringVar(&v.target, "target", "", "simulate a machine: os/arch[:distro[:version]], e.g. linux/amd64:ubuntu:26.04")
	f.StringVar(&v.mgr, "managers", "", "with --target: the managers it has, comma separated")
	f.BoolVar(&v.json, "json", false, "print the plan as JSON")
}

func (c *commandDefinition) runPlan(cmd *cobra.Command, args []string, v planFlags) error {
	if err := checkValueFlags(cmd, "file", "catalog", "target", "managers"); err != nil {
		return err
	}
	for _, g := range v.groups {
		if strings.TrimSpace(g) == "" {
			return refusef("--group needs a value")
		}
	}
	if cmd.Flags().Changed("managers") && !cmd.Flags().Changed("target") {
		return refusef("--managers describes the simulated machine of --target; on this machine envmgr detects the managers itself (use --target to simulate one)")
	}
	req := ipkg.Request{Groups: v.groups, Names: args, CatalogPath: v.catalog, Bootstrap: true}
	if v.target != "" {
		m, err := ipkg.ParseTarget(v.target)
		if err != nil {
			return refusef("%s", printable(err.Error()))
		}
		var list []string
		if v.mgr != "" {
			list = strings.Split(v.mgr, ",")
		}
		mgrs, err := ipkg.TargetManagers(m, list)
		if err != nil {
			return refusef("%s", printable(err.Error()))
		}
		req.Target = &ipkg.Target{Machine: m, Managers: mgrs}
	}
	if v.file != "" {
		abs, err := filepath.Abs(v.file)
		if err != nil {
			return refusef("--file %s: %s", strconv.Quote(v.file), printable(err.Error()))
		}
		// A path the person typed: their own file (its origin line, if any,
		// still lowers it).
		req.File = v.file
		req.Policy = pkgfile.Private
		req.Origin = pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: abs}
	}

	svc, err := c.deps.service()
	if err != nil {
		return failed(err)
	}
	res, err := svc.PlanDetailed(ctxOf(cmd), req, manager.Mode{})
	if errors.Is(err, pkgfile.ErrNoFile) {
		return noFile(err)
	}
	if err != nil {
		return failed(err)
	}
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	warn(stderr, res.Warnings)
	if v.json {
		for _, n := range res.Notes {
			fmt.Fprintln(stderr, "note: "+printable(n))
		}
		if err := plan.RenderJSON(stdout, res.Plan); err != nil {
			return failed(err)
		}
	} else if err := renderPlanText(stdout, res); err != nil {
		return failed(err)
	}
	var unknown []string
	for _, e := range res.Plan.Entries {
		if e.Status == plan.Unknown {
			unknown = append(unknown, strconv.Quote(e.Name))
		}
	}
	if len(unknown) > 0 {
		word := "package"
		if len(unknown) > 1 {
			word = "packages"
		}
		where := "the catalog"
		if res.Plan.FilePath != "" || res.Plan.FileHash != "" {
			where = "the catalog or the package file"
		}
		return exitcode.New(exitcode.Failed, fmt.Errorf("unknown %s %s: not in %s (envmgr packages search <text> looks one up)", word, strings.Join(unknown, ", "), where))
	}
	return nil
}

// renderPlanText is plan.RenderText with the service's notes in the
// header, after the Managers line.
func renderPlanText(w io.Writer, res ipkg.Result) error {
	var buf bytes.Buffer
	if err := plan.RenderText(&buf, res.Plan); err != nil {
		return err
	}
	out := buf.String()
	if len(res.Notes) > 0 {
		var notes strings.Builder
		for _, n := range res.Notes {
			notes.WriteString("Note: " + printable(n) + "\n")
		}
		if i := strings.Index(out, "\n\n"); i >= 0 {
			out = out[:i+1] + notes.String() + out[i+1:]
		} else {
			out = notes.String() + out
		}
	}
	_, err := io.WriteString(w, out)
	return err
}
