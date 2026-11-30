package packages

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/spf13/cobra"
)

const searchLong = `Look packages up in envmgr's built-in catalog by name, program name or
description (ignoring case). Each line shows the package name to use in a
package file or with envmgr packages plan, its description and the managers
the catalog knows it for. Exit code 0 also when nothing matches.`

// maxSearch caps the search text.
const maxSearch = 200

func (c *commandDefinition) searchCommand() {
	leaf(c.cmd, "search <text>", "Look a package up in envmgr's catalog", searchLong, cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error { return runSearch(cmd.OutOrStdout(), args[0]) })
}

func runSearch(w io.Writer, text string) error {
	if utf8.RuneCountInString(text) > maxSearch {
		return refusef("the search text is longer than %d characters", maxSearch)
	}
	if !utf8.ValidString(text) {
		return refusef("the search text is not valid UTF-8")
	}
	cat, _, _, err := ipkg.Catalog("")
	if err != nil {
		return failed(err)
	}
	hits := cat.Search(text)
	if len(hits) == 0 {
		_, err := fmt.Fprintf(w, "No package in the catalog %s matches %s.\n", ipkg.Safe(cat.ID), strconv.Quote(text))
		return err
	}
	width := 0
	for _, p := range hits {
		width = max(width, utf8.RuneCountInString(ipkg.Safe(p.Name)))
	}
	var b strings.Builder
	for _, p := range hits {
		name := ipkg.Safe(p.Name)
		line := "  " + name + strings.Repeat(" ", width-utf8.RuneCountInString(name)) + "  " + ipkg.Safe(p.Description)
		if m := managersOf(p); m != "" {
			line += "  [" + m + "]"
		}
		b.WriteString(line + "\n")
	}
	word := "packages"
	if len(hits) == 1 {
		word = "package"
	}
	fmt.Fprintf(&b, "\n%d %s. envmgr packages plan <name> shows how one would be installed here.\n", len(hits), word)
	_, err = io.WriteString(w, b.String())
	return err
}

// managersOf lists the managers p has sources for, sorted, or "manual"
// when it has only manual notes.
func managersOf(p catalog.Package) string {
	var ms []string
	for m := range p.Sources {
		ms = append(ms, ipkg.Safe(string(m)))
	}
	sort.Strings(ms)
	if len(ms) == 0 && len(p.Manual) > 0 {
		return "manual"
	}
	return strings.Join(ms, ", ")
}
