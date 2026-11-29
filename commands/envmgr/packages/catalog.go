package packages

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/helpers"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	ipkg "github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/types"
	"github.com/spf13/cobra"
)

// maxRetiredBytes caps a --retired file (a hand-written YAML file).
const maxRetiredBytes = 256 << 10

const catalogLong = `For the catalog repository: validate a folder of package source files and
build the index envmgr reads. Both read only their arguments: no clock, no
git, no network. The same input always builds the same bytes.

  envmgr packages catalog validate <dir> [--retired <file>]
  envmgr packages catalog build <dir> -o index.json --id <catalog id> --revision <n>
      --generated <RFC 3339 time> [--commit <sha>] [--retired <file>]`

func (c *commandDefinition) catalogCommand() {
	group := &cobra.Command{
		Use:           "catalog",
		Short:         "Validate and build a package catalog (for the catalog repository)",
		Long:          catalogLong,
		Hidden:        true,
		Args:          refusedArgs(cobra.NoArgs),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			helpers.CobraHelper.ShowHelp(cmd, &types.CobraHelpOptions{Title: "envmgr packages catalog"})
			return nil
		},
	}
	helpers.CobraHelper.AddCommandToParent(group, c.cmd)

	var vRetired string
	validate := leaf(group, "validate <dir>", "Validate a folder of catalog source files", "", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			if err := checkValueFlags(cmd, "retired"); err != nil {
				return err
			}
			return runValidate(cmd, args[0], vRetired)
		})
	validate.Flags().StringVar(&vRetired, "retired", "", "the retired-names list (policy/retired.yaml)")

	var b buildFlags
	build := leaf(group, "build <dir>", "Build a catalog index from a folder of source files", "", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error { return runBuild(cmd, args[0], b) })
	f := build.Flags()
	f.StringVarP(&b.out, "output", "o", "", "the index file to write (required)")
	f.StringVar(&b.id, "id", "", "the catalog id (required)")
	f.Int64Var(&b.revision, "revision", 0, "the catalog revision, 1 or more (required)")
	f.StringVar(&b.generated, "generated", "", "the build time to write, RFC 3339 (required; envmgr never reads the clock)")
	f.StringVar(&b.commit, "commit", "", "the source commit to write (7-64 lower-case hex digits; default none)")
	f.StringVar(&b.retired, "retired", "", "the retired-names list (policy/retired.yaml)")
}

type buildFlags struct {
	out, id, generated, commit, retired string
	revision                            int64
}

var commitRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

func runBuild(cmd *cobra.Command, dir string, b buildFlags) error {
	// Checked here rather than with MarkFlagRequired, whose error cobra does
	// not pass through the flag error function (it would exit 1, not 2).
	for _, n := range []string{"output", "id", "revision", "generated"} {
		if !cmd.Flags().Changed(n) {
			return refusef("--%s is required (see %s --help)", n, cmd.CommandPath())
		}
	}
	if err := checkValueFlags(cmd, "output", "id", "generated", "commit", "retired"); err != nil {
		return err
	}
	if !pkgid.ValidName(b.id) {
		return refusef("--id %s is not a valid catalog id: use 1-64 lower-case letters, digits, '.', '_' and '-'", strconv.Quote(b.id))
	}
	if b.revision < 1 {
		return refusef("--revision must be 1 or more")
	}
	gen, err := time.Parse(time.RFC3339, b.generated)
	if err != nil {
		return refusef("--generated %s is not an RFC 3339 time such as 2026-11-29T00:00:00Z", strconv.Quote(b.generated))
	}
	if b.commit != "" && !commitRe.MatchString(b.commit) {
		return refusef("--commit %s must be 7-64 lower-case hex digits", strconv.Quote(b.commit))
	}
	fsys, err := catalogDir(dir)
	if err != nil {
		return failed(err)
	}
	retired, err := readRetired(b.retired)
	if err != nil {
		return failed(err)
	}
	data, err := catalog.Build(fsys, catalog.Meta{ID: b.id, Revision: b.revision, Generated: gen, Commit: b.commit}, retired)
	if err != nil {
		return failed(err)
	}
	out, err := filepath.Abs(b.out)
	if err != nil {
		return refusef("-o %s: %s", strconv.Quote(b.out), printable(err.Error()))
	}
	if err := writeAtomic(out, data); err != nil {
		return failed(err)
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s (%d bytes): catalog %s revision %d.\n", ipkg.Safe(out), len(data), b.id, b.revision)
	return failed(err)
}

func runValidate(cmd *cobra.Command, dir, retiredPath string) error {
	fsys, err := catalogDir(dir)
	if err != nil {
		return failed(err)
	}
	retired, err := readRetired(retiredPath)
	if err != nil {
		return failed(err)
	}
	if err := catalog.Validate(fsys, retired); err != nil {
		return failed(err)
	}
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return failed(err)
	}
	abs, _ := filepath.Abs(dir)
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: valid (%d %s).\n", ipkg.Safe(abs), len(entries), plural(len(entries), "package", "packages"))
	return failed(err)
}

// catalogDir checks that dir is a folder and returns it as an fs.FS.
// catalog.Validate refuses links and anything but regular files in it.
func catalogDir(dir string) (fs.FS, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, exitcode.New(exitcode.Refused, fmt.Errorf("catalog folder %s: %s", strconv.Quote(dir), printable(err.Error())))
	}
	fi, err := os.Stat(abs)
	switch {
	case err != nil && os.IsNotExist(err):
		return nil, fmt.Errorf("catalog folder %s does not exist", ipkg.Safe(abs))
	case err != nil:
		return nil, fmt.Errorf("catalog folder %s cannot be read: %s", ipkg.Safe(abs), osErrText(err))
	case !fi.IsDir():
		return nil, fmt.Errorf("catalog folder %s is not a folder", ipkg.Safe(abs))
	}
	return os.DirFS(abs), nil
}

func readRetired(path string) ([]catalog.Retired, error) {
	if path == "" {
		return nil, nil
	}
	data, err := ipkg.ReadArgFile("retired list", path, maxRetiredBytes)
	if err != nil {
		return nil, err
	}
	return catalog.ParseRetired(data)
}

// writeAtomic writes data to path through a temporary file in the same
// folder, renamed over it, so a reader never sees half an index.
func writeAtomic(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, strings.ReplaceAll(filepath.Base(path), "*", "_")+".tmp-*")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %s", ipkg.Safe(dir), osErrText(err))
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o644)
	}
	if err != nil {
		return fmt.Errorf("cannot write %s: %s", ipkg.Safe(name), osErrText(err))
	}
	if err = os.Rename(name, path); err != nil {
		return fmt.Errorf("cannot write %s: %s", ipkg.Safe(path), osErrText(err))
	}
	return nil
}

// osErrText is an OS error without the path it repeats.
func osErrText(err error) string {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	return printable(err.Error())
}
