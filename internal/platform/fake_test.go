package platform

import (
	"errors"
	"io/fs"
	"time"
)

// fakeMachine is a simulated machine: files with content, executables and
// environment variables. Anything not listed does not exist.
type fakeMachine struct {
	goos, goarch string
	files        map[string]string      // path -> content
	fileErrs     map[string]error       // path -> read error
	modes        map[string]fs.FileMode // path -> mode for stat (executables)
	env          map[string]string
	euid         int
	elevated     bool
	reads        []string
}

func (f *fakeMachine) inputs() inputs {
	return inputs{
		goos:   f.goos,
		goarch: f.goarch,
		readFile: func(p string) ([]byte, error) {
			f.reads = append(f.reads, p)
			if err, ok := f.fileErrs[p]; ok {
				return nil, err
			}
			if c, ok := f.files[p]; ok {
				return []byte(c), nil
			}
			return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
		},
		stat: func(p string) (fs.FileInfo, error) {
			if m, ok := f.modes[p]; ok {
				return fakeInfo{name: p, mode: m}, nil
			}
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		},
		getenv:   func(k string) string { return f.env[k] },
		euid:     func() int { return f.euid },
		elevated: func() bool { return f.elevated },
	}
}

var errDenied = &fs.PathError{Op: "open", Err: errors.New("permission denied")}

type fakeInfo struct {
	name string
	mode fs.FileMode
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return 1 }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return nil }
