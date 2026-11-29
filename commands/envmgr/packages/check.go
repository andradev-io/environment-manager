package packages

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/spf13/cobra"
)

const checkLong = `Validate the package file without planning anything. It only reads.

Without --public the file is read as your own (a file you name or that
envmgr finds); a file with an origin line is still read as someone else's
setup. Names that are neither in the catalog nor mapped by the file are
reported.

With --public the publication rules apply as well (no origin line, no
comments, catalog names only, no mappings or binaries, size and count
limits), names are checked against the --catalog index or the built-in
catalog, and every reason is listed.

Exit codes: 0 valid, 1 problems found (or no file, or a bad catalog), 2 bad
flags.`

func (c *commandDefinition) checkCommand() {
	var file, cat string
	var public bool
	cmd := leaf(c.cmd, "check", "Validate the package file (reads only)", checkLong, cobra.NoArgs,
		func(cmd *cobra.Command, _ []string) error {
			if err := checkValueFlags(cmd, "file", "catalog"); err != nil {
				return err
			}
			return c.runCheck(cmd, ipkg.CheckRequest{File: file, Public: public, CatalogPath: cat})
		})
	f := cmd.Flags()
	f.StringVar(&file, "file", "", "package file (default: the dotfiles repository's, else the envmgr home's)")
	f.BoolVar(&public, "public", false, "apply the publication rules and require catalog names")
	f.StringVar(&cat, "catalog", "", "check names against this catalog index instead of the built-in one")
}

func (c *commandDefinition) runCheck(cmd *cobra.Command, r ipkg.CheckRequest) error {
	svc, err := c.deps.service()
	if err != nil {
		return failed(err)
	}
	rep, err := svc.Check(ctxOf(cmd), r)
	if errors.Is(err, pkgfile.ErrNoFile) {
		return noFile(err)
	}
	if err != nil {
		return failed(err)
	}
	warn(cmd.ErrOrStderr(), rep.Warnings)

	var b strings.Builder
	b.WriteString("Package file: " + ipkg.Safe(rep.Path) + "\n")
	for _, ig := range rep.Ignored {
		b.WriteString("Note: ignored " + ipkg.Safe(ig) + ": the dotfiles repository's package file wins\n")
	}
	catLine := fmt.Sprintf("Catalog: %s revision %d", ipkg.Safe(rep.CatalogID), rep.CatalogRevision)
	if rep.LocalCatalog {
		catLine += ", from --catalog (not reviewed by envmgr)"
	}
	b.WriteString(catLine + "\n")
	rules := "your own file"
	if r.Public {
		rules = "publication rules"
	}
	b.WriteString("Checked with: " + rules + "\n")
	// With --public it is the publisher's own file: the publication rules
	// decide, and an origin line is one of the problems listed.
	if !r.Public && rep.Parsed {
		switch {
		case rep.OriginRef != "":
			owner := ""
			if rep.OwnerID > 0 {
				owner = fmt.Sprintf(", owner id %d", rep.OwnerID)
			}
			b.WriteString(fmt.Sprintf("Read as: someone else's setup (origin %s%s); envmgr packages adopt makes it your own\n", strconv.Quote(rep.OriginRef), owner))
		case rep.Effective == pkgfile.Private:
			b.WriteString("Read as: your own file\n")
		default:
			b.WriteString("Read as: someone else's setup\n")
		}
	}
	if rep.Groups > 0 {
		b.WriteString(fmt.Sprintf("%d %s, %d %s\n", rep.Groups, plural(rep.Groups, "group", "groups"), rep.Items, plural(rep.Items, "item", "items")))
	}
	if len(rep.Problems) > 0 {
		b.WriteString("\nProblems:\n")
		for _, p := range rep.Problems {
			b.WriteString("  - " + printable(p) + "\n")
		}
	}
	if len(rep.Unknown) > 0 {
		b.WriteString("\nUnknown packages:\n")
		for _, u := range rep.Unknown {
			b.WriteString("  - " + printable(u) + "\n")
		}
	}
	if rep.OK() {
		b.WriteString("\nOK.\n")
	}
	if _, err := fmt.Fprint(cmd.OutOrStdout(), b.String()); err != nil {
		return failed(err)
	}
	if !rep.OK() {
		n := len(rep.Problems) + len(rep.Unknown)
		return exitcode.New(exitcode.Failed, fmt.Errorf("the package file has %d %s", n, plural(n, "problem", "problems")))
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
