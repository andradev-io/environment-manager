package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/packages"
)

// State files (packages-approved.json, packages.json) live in the envmgr
// home. They decide what runs unattended, so:
//
//   - reading is strict: the path must be a regular file, not a link (it is
//     looked at with Lstat and, on Unix, opened with O_NOFOLLOW and without
//     blocking), the same file before and after opening, at most maxState
//     bytes; on Unix it must be owned by this user and not writable by group
//     or others. The JSON must hold no duplicate key, no unknown key and
//     nothing after the document;
//   - writing is atomic: a new 0600 file in the same folder, synced, renamed
//     over the old one. A target that exists but is not a regular file (a
//     link) is refused, so no write is redirected elsewhere.

// maxState caps a state file.
const maxState = 1 << 20

// errNotStateFile is matched by readState when the path is not a plain file
// of this user.
var errNotStateFile = errors.New("not a plain file of this user")

// readState reads a state file; fs.ErrNotExist when it does not exist.
func readState(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w (it is a link or a special file)", packages.Safe(path), errNotStateFile)
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, fmt.Errorf("%s: %w (it changed while it was opened)", packages.Safe(path), errNotStateFile)
	}
	if why := ownerProblem(after); why != "" {
		return nil, fmt.Errorf("%s: %w (%s)", packages.Safe(path), errNotStateFile, why)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxState+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxState {
		return nil, fmt.Errorf("%s is larger than %d bytes", packages.Safe(path), maxState)
	}
	return data, nil
}

// writeState writes data to path atomically (0600).
func writeState(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %w (it is a link or a special file); remove it first", packages.Safe(path), errNotStateFile)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil && !isWindows() {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		done = true
		return err
	}
	done = true
	return nil
}

// decodeStrict decodes one JSON document into v: no duplicate key anywhere,
// no unknown key, nothing after it.
func decodeStrict(data []byte, v any) error {
	if err := noDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("something follows the JSON document")
	}
	return nil
}

// noDuplicateKeys walks the tokens of a JSON document and refuses an object
// that names a key twice (encoding/json would keep the last silently).
func noDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var walk func(depth int) error
	walk = func(depth int) error {
		if depth > 32 {
			return errors.New("nested too deeply")
		}
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key, _ := k.(string)
				if seen[key] {
					return fmt.Errorf("the key %q appears twice", key)
				}
				seen[key] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case '[':
			for dec.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return walk(0)
}
