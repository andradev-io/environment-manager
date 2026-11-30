package packages

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
)

// ReadArgFile reads a file named on the command line (--catalog, --retired)
// as data: it must be a regular file (after following links) of at most max
// bytes. It never blocks on a named pipe or device: the type is checked
// before and after opening (on Unix the file is opened with O_NONBLOCK), and
// a file that changed identity in between is refused. Error texts are safe
// for a terminal (the path is quoted when needed, the OS error does not
// repeat it).
func ReadArgFile(what, p string, max int64) ([]byte, error) {
	if p == "" {
		return nil, fmt.Errorf("no %s file given", what)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return nil, fileErr(what, p, err)
	}
	before, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%s %s does not exist", what, Safe(abs))
		}
		return nil, fileErr(what, abs, err)
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%s %s is not a regular file", what, Safe(abs))
	}
	f, err := openNoBlock(abs)
	if err != nil {
		return nil, fileErr(what, abs, err)
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return nil, fileErr(what, abs, err)
	}
	if !now.Mode().IsRegular() || !os.SameFile(before, now) {
		return nil, fmt.Errorf("%s %s changed while it was opened; try again", what, Safe(abs))
	}
	if now.Size() > max {
		return nil, fmt.Errorf("%s %s is %d bytes; the limit is %d bytes", what, Safe(abs), now.Size(), max)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, fileErr(what, abs, err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s %s is larger than the limit of %d bytes", what, Safe(abs), max)
	}
	return data, nil
}

// loadCatalog returns the catalog of a request: the --catalog index when
// path is set (untrusted: LocalCatalog), else the built-in one. Warnings
// are the parts of the index that were skipped (section 4.5), safe for a
// terminal.
func loadCatalog(path string) (*catalog.Catalog, bool, []string, error) {
	if path == "" {
		return catalog.Builtin(), false, nil, nil
	}
	data, err := ReadArgFile("catalog index", path, catalog.MaxIndexBytes)
	if err != nil {
		return nil, false, nil, err
	}
	c, warns, err := catalog.ParseIndex(bytes.NewReader(data))
	if err != nil {
		abs, _ := filepath.Abs(path)
		return nil, false, nil, fmt.Errorf("catalog index %s: %v", Safe(abs), err)
	}
	var out []string
	for _, w := range warns {
		out = append(out, describeWarning(w))
	}
	return c, true, out, nil
}

// describeWarning: the fields of a catalog.Warning are safe to print
// (ParseIndex quotes invalid text); Safe is applied again anyway.
func describeWarning(w catalog.Warning) string {
	s := "catalog: "
	if w.Package != "" {
		s += "package " + Safe(w.Package) + ": "
	}
	if w.Source != "" {
		s += Safe(w.Source) + ": "
	}
	return s + Safe(w.Reason) + " (skipped)"
}
