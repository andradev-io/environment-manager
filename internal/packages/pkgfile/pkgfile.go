// Package pkgfile holds the types of envmgr's package file
// (.envmgr.packages.yaml, phase 4 plan, sections 3.2 and 4.4) and the parts
// of its logic that need no YAML: Hash and File.Select.
//
// The YAML reader (Parse), CheckPublishable, Adopt and Locate are not here
// yet: they need a YAML library that has not been approved.
package pkgfile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// Policy is how far a package file is trusted (section 4.4).
type Policy int

// The zero value is the strict one: a caller that forgets to set a policy
// gets Public.
const (
	Public Policy = iota
	Private
)

// String returns "public", "private", or a placeholder for an unknown value.
func (p Policy) String() string {
	switch p {
	case Public:
		return "public"
	case Private:
		return "private"
	}
	return fmt.Sprintf("Policy(%d)", int(p))
}

// Mapping is a private mapping of an item to a manager's id.
type Mapping struct{ ID, Bucket string }

// Item is one entry of a group.
type Item struct {
	Name             string
	OS, Arch, Distro []string
	Via              pkgid.Manager
	Map              map[pkgid.Manager]Mapping
	Binaries         []string
	Line             int // line in the file, 0 when the item does not come from a file
}

// FileOrigin is the file's "origin" key (4.4).
type FileOrigin struct {
	Ref     string
	OwnerID int64
}

// File is a parsed package file.
type File struct {
	Version     int
	Description string
	Origin      *FileOrigin // present: the effective policy is Public
	Effective   Policy      // the caller's policy, lowered to Public when Origin is set
	Prefer      map[string][]string
	Groups      []Group // file order kept
}

// Group is a named list of items.
type Group struct {
	Name  string
	Items []Item
}

// OriginKind says where a package file came from.
type OriginKind string

// The origin kinds. The zero value is unknown.
const (
	OriginUnknown  OriginKind = ""
	OriginPath     OriginKind = "path"
	OriginDotfiles OriginKind = "dotfiles"
	OriginHome     OriginKind = "home"
	OriginHub      OriginKind = "hub"
	OriginURL      OriginKind = "url"
)

// Origin is where a package file came from. Ref is untrusted text: check it
// with pkgid.CheckText before showing it.
type Origin struct {
	Kind    OriginKind
	Ref     string
	OwnerID int64
}

// Location is a located package file: its path, where it came from, and
// default locations that were found but ignored.
type Location struct {
	Path    string
	Origin  Origin
	Ignored []string
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Hash returns the lower-case hex SHA-256 of data after removing a leading
// UTF-8 BOM and turning every CRLF into LF, so the same file saved on
// Windows or Unix hashes the same. A lone CR is kept.
func Hash(data []byte) string {
	data = bytes.TrimPrefix(data, utf8BOM)
	sum := sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}
