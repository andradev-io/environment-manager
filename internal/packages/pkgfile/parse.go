package pkgfile

import (
	"math"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// SupportedVersion is the package file version this envmgr reads.
const SupportedVersion = 1

// Size and count limits (section 4.4).
const (
	MaxBytes         = strictyaml.MaxBytesNormal // a package file
	MaxBytesPublic   = strictyaml.MaxBytesPublic // a file parsed as Public, and a published setup
	MaxGroups        = 100
	MaxItems         = 1000
	MaxPublishGroups = 50
	MaxPublishItems  = 500

	maxDescription = 200
	maxOriginRef   = 200
)

// ErrInvalid is matched (errors.Is) by every error Parse returns about the
// file, and by the reasons of CheckPublishable and the refusals of Adopt
// that are about the file's content.
var ErrInvalid = strictyaml.ErrInvalid

// Top-level keys of version 1.
const (
	keyVersion     = "version"
	keyDescription = "description"
	keyPrefer      = "prefer"
	keyGroups      = "groups"
	keyOrigin      = "origin"
	keyReleases    = "releases" // reserved for phase 8, an error in version 1
)

var topKeys = []string{keyVersion, keyDescription, keyPrefer, keyGroups, keyOrigin}

// Item option keys besides the manager keys.
const (
	optOS       = "os"
	optArch     = "arch"
	optDistro   = "distro"
	optVia      = "via"
	optBinaries = "binaries"
	optVersion  = "version" // pinning, refused
)

// optionKeys are the keys an item's options may have: the filters, via,
// binaries and every manager key.
var optionKeys = func() []string {
	out := []string{optOS, optArch, optDistro, optVia, optBinaries}
	for _, m := range pkgid.All() {
		out = append(out, string(m))
	}
	return out
}()

var (
	osNames   = []string{"linux", "darwin", "windows"}
	archNames = []string{"amd64", "arm64", "386", "arm", "riscv64"}
)

// Tokens of prefer besides the manager keys (section 3.4).
const (
	tokenNative  = "native"
	tokenRelease = "release" // accepted, and without effect, in every version
)

// Parse reads a package file (section 4.4) under policy p. Only Private is
// Private: the zero value and every other value are Public. A file with an
// "origin" key is read under the Public rules whatever p says, and its
// File.Effective is Public; the key can only lower trust.
//
// Under Public the file may be at most MaxBytesPublic bytes and may not map
// an item to a manager id or name its binaries. Every error is about the
// file, names its line (and key where there is one), quotes file text, and
// matches ErrInvalid.
func Parse(data []byte, p Policy) (*File, error) {
	limit := MaxBytesPublic
	if p == Private {
		limit = MaxBytes
	}
	doc, err := strictyaml.Parse(data, strictyaml.Options{MaxBytes: limit})
	if err != nil {
		return nil, err
	}
	f, err := decode(doc, p, false)
	if err != nil {
		return nil, err
	}
	if f.Effective != Private && len(data) > MaxBytesPublic {
		return nil, strictyaml.ErrorAt(0, "", "the file is %d bytes; a file with an origin key (someone else's setup) may have at most %d bytes", len(data), MaxBytesPublic)
	}
	return f, nil
}

// decoder carries the state of one decode.
type decoder struct {
	public bool        // the Public rules apply to items
	origin *FileOrigin // the file's origin, for messages
	items  int
}

// decode turns a parsed document into a File. lift is for Adopt only: the
// Private rules apply to items even when the file has an origin (the origin
// is still read and checked), so that a copy to which someone added a
// mapping can still be adopted.
func decode(doc *strictyaml.Document, p Policy, lift bool) (*File, error) {
	root := doc.Root()
	if root.Kind() != strictyaml.Mapping {
		return nil, root.Errorf("the file must be a mapping of keys (version: 1, groups: ...), found %s", found(root))
	}
	f := &File{}
	// A version is read first, so that a newer file says "update envmgr"
	// rather than naming its new keys; a missing one is reported after the
	// key check, so that "Version: 1" gets its line and a "did you mean".
	if v := root.Get(keyVersion); v != nil {
		if err := decodeVersion(v, f); err != nil {
			return nil, err
		}
	}
	for _, pr := range root.Pairs() {
		switch k := pr.Key.Raw(); k {
		case keyVersion, keyDescription, keyPrefer, keyGroups, keyOrigin:
		case keyReleases:
			return nil, pr.Key.Errorf("%s is reserved for pinned releases, which version %d package files do not support; remove it (it is never allowed in someone else's file)", keyReleases, SupportedVersion)
		default:
			return nil, strictyaml.UnknownKey(pr.Key, topKeys)
		}
	}
	if f.Version == 0 {
		return nil, strictyaml.ErrorAt(0, "", "the key %q is required; write version: %d at the top of the file", keyVersion, SupportedVersion)
	}

	if v := root.Get(keyOrigin); v != nil {
		o, err := decodeOrigin(root)
		if err != nil {
			return nil, err
		}
		f.Origin = o
	}
	f.Effective = Public
	if p == Private && f.Origin == nil {
		f.Effective = Private
	}
	d := &decoder{public: f.Effective != Private && !lift, origin: f.Origin}

	if v := root.Get(keyDescription); v != nil {
		s, err := v.AsString()
		if err != nil {
			return nil, err
		}
		if err := pkgid.CheckText(s, maxDescription); err != nil {
			return nil, v.Errorf("%v", err)
		}
		f.Description = s
	}
	if v := root.Get(keyPrefer); v != nil {
		prefer, err := decodePrefer(v)
		if err != nil {
			return nil, err
		}
		f.Prefer = prefer
	}
	pr, ok := root.Lookup(keyGroups)
	if !ok {
		return nil, strictyaml.ErrorAt(0, "", "the key %q is required: groups of package names, such as groups: {base: [git, ripgrep]}", keyGroups)
	}
	groups, err := d.decodeGroups(pr)
	if err != nil {
		return nil, err
	}
	f.Groups = groups
	return f, nil
}

func decodeVersion(v *strictyaml.Node, f *File) error {
	n, err := v.AsInt(0, math.MaxInt64)
	if err != nil {
		return err
	}
	switch {
	case n > SupportedVersion:
		return v.Errorf("this file is version %d; this envmgr reads version %d only: update envmgr (envmgr update)", n, SupportedVersion)
	case n < 1:
		return v.Errorf("version %d is not valid; write version: %d", n, SupportedVersion)
	}
	f.Version = int(n)
	return nil
}

// decodeOrigin reads the origin key: one line, flow form, {ref: "...",
// ownerId: n}.
func decodeOrigin(root *strictyaml.Node) (*FileOrigin, error) {
	pr, _ := root.Lookup(keyOrigin)
	k, v := pr.Key, pr.Value
	const shape = `origin: {ref: "hub:owner/name", ownerId: 123}`
	if v.Kind() != strictyaml.Mapping || !v.Flow() {
		return nil, k.Errorf("origin must be written on one line as %s, found %s", shape, found(v))
	}
	if k.EndLine() != k.Line() || v.Line() != k.Line() || v.EndLine() != k.Line() {
		return nil, k.Errorf("origin must be written on one line as %s (it spans lines %d to %d)", shape, k.Line(), v.EndLine())
	}
	if err := v.CheckKeys("ref", "ownerId"); err != nil {
		return nil, err
	}
	o := &FileOrigin{}
	ref := v.Get("ref")
	if ref == nil {
		return nil, v.Errorf("origin needs ref, written as %s", shape)
	}
	if ref.Kind() == strictyaml.Scalar && !ref.Quoted() {
		return nil, ref.Errorf("ref must be in quotes, as in %s", shape)
	}
	s, err := ref.AsString()
	if err != nil {
		return nil, err
	}
	if strings.TrimFunc(s, unicode.IsSpace) == "" {
		return nil, ref.Errorf("ref is empty or blank")
	}
	if strings.TrimFunc(s, unicode.IsSpace) != s {
		// a ref is an identity shown to the person: "hub:a" and " hub:a "
		// must not look alike and differ
		return nil, ref.Errorf("ref %s starts or ends with a space; remove it", strictyaml.Quote(s))
	}
	if err := pkgid.CheckText(s, maxOriginRef); err != nil {
		return nil, ref.Errorf("%v", err)
	}
	o.Ref = s
	if id := v.Get("ownerId"); id != nil {
		n, err := id.AsInt(1, math.MaxInt64)
		if err != nil {
			return nil, err
		}
		o.OwnerID = n
	}
	return o, nil
}

func decodePrefer(v *strictyaml.Node) (map[string][]string, error) {
	pairs, err := v.AsMapping()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(pairs))
	for _, pr := range pairs {
		os := pr.Key.Raw()
		if !contains(osNames, os) {
			if os == "macos" || os == "osx" {
				return nil, pr.Key.Errorf("write darwin for macOS (the keys of prefer are linux, darwin and windows)")
			}
			return nil, strictyaml.UnknownKey(pr.Key, osNames)
		}
		if pr.Value.Kind() != strictyaml.Sequence {
			return nil, pr.Value.Errorf("prefer %s is a list of managers, such as %s: [%s], found %s", os, os, exampleManagers(os), found(pr.Value))
		}
		toks, err := pr.Value.AsStrings()
		if err != nil {
			return nil, err
		}
		for i, t := range toks {
			if err := checkPreferToken(os, t); err != nil {
				return nil, pr.Value.Items()[i].Errorf("%s", err.Error())
			}
		}
		out[os] = toks
	}
	return out, nil
}

func exampleManagers(os string) string {
	switch os {
	case "darwin":
		return "brew"
	case "windows":
		return "winget, scoop, choco"
	}
	return "native, nix, flatpak"
}

// checkPreferToken accepts a manager key, native (Linux) and release (no
// effect, section 4.4).
func checkPreferToken(os, t string) error {
	switch {
	case t == tokenRelease:
		return nil
	case t == tokenNative:
		if os != "linux" {
			return plainError("native means the Linux distribution's manager; under " + os + " name the managers, such as " + exampleManagers(os))
		}
		return nil
	case pkgid.Known(pkgid.Manager(t)):
		return nil
	case pkgid.Reserved(pkgid.Manager(t)):
		return plainError(strictyaml.Quote(t) + " cannot be used: " + reservedReason(t))
	}
	msg := strictyaml.Quote(t) + " is not a manager, native or release"
	if s := strictyaml.Suggest(t, preferTokens()); s != "" {
		msg += "; did you mean " + strictyaml.Quote(s) + "?"
	}
	return plainError(msg + " (a newer envmgr may support it)")
}

func preferTokens() []string {
	out := []string{tokenNative, tokenRelease}
	for _, m := range pkgid.All() {
		out = append(out, string(m))
	}
	return out
}

// reservedReason is why a reserved key (zypper, apk, release) is refused.
func reservedReason(k string) string {
	if err := pkgid.CheckID(pkgid.Manager(k), "x"); err != nil {
		// "invalid package manager "zypper": zypper is not supported yet"
		if _, after, ok := strings.Cut(err.Error(), ": "); ok {
			return after
		}
	}
	return "it is reserved"
}

type plainError string

func (e plainError) Error() string { return string(e) }

func (d *decoder) decodeGroups(pr strictyaml.Pair) ([]Group, error) {
	v := pr.Value
	if v.Kind() != strictyaml.Mapping {
		return nil, v.Errorf("groups is a mapping of group names to lists of packages, such as groups: {base: [git, ripgrep]}, found %s", found(v))
	}
	pairs := v.Pairs()
	if len(pairs) == 0 {
		return nil, v.Errorf("groups is empty; add at least one group, such as base: [git]")
	}
	if len(pairs) > MaxGroups {
		return nil, v.Errorf("the file has %d groups; the limit is %d", len(pairs), MaxGroups)
	}
	out := make([]Group, 0, len(pairs))
	for _, g := range pairs {
		name := g.Key.Raw()
		if !pkgid.ValidName(name) {
			return nil, g.Key.Errorf("invalid group name %s: use 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit", strictyaml.Quote(name))
		}
		if g.Value.Kind() != strictyaml.Sequence {
			return nil, g.Value.Errorf("a group is a list of package names, such as %s: [git, ripgrep] or lines starting with \"- \", found %s", name, found(g.Value))
		}
		grp := Group{Name: name, Items: []Item{}}
		for _, n := range g.Value.Items() {
			d.items++
			if d.items > MaxItems {
				return nil, n.Errorf("the file has more than %d items", MaxItems)
			}
			it, err := d.decodeItem(n)
			if err != nil {
				return nil, err
			}
			grp.Items = append(grp.Items, it)
		}
		out = append(out, grp)
	}
	return out, nil
}

// decodeItem reads a name, or a mapping with one key (the name) whose value
// is a mapping of options.
func (d *decoder) decodeItem(n *strictyaml.Node) (Item, error) {
	switch n.Kind() {
	case strictyaml.Scalar:
		name, err := n.AsString()
		if err != nil {
			return Item{}, err
		}
		if err := checkItemName(n, name); err != nil {
			return Item{}, err
		}
		return Item{Name: name, Line: n.Line()}, nil
	case strictyaml.Sequence:
		return Item{}, n.Errorf("an item is a package name or name: {options}, found a list")
	}
	pairs := n.Pairs()
	if len(pairs) != 1 {
		return Item{}, n.Errorf("an item is a package name or name: {options} with one name, found %d keys (are the options indented under the name?)", len(pairs))
	}
	k, v := pairs[0].Key, pairs[0].Value
	name := k.Raw()
	if err := checkItemName(k, name); err != nil {
		return Item{}, err
	}
	if v.Kind() != strictyaml.Mapping {
		return Item{}, v.Errorf("the options of %s are a mapping, such as %s: {os: [linux]}; for no options write the name alone; found %s", name, name, found(v))
	}
	it := Item{Name: name, Line: k.Line()}
	for _, o := range v.Pairs() {
		if err := d.decodeOption(&it, o); err != nil {
			return Item{}, err
		}
	}
	return it, nil
}

func checkItemName(n *strictyaml.Node, name string) error {
	if pkgid.ValidName(name) {
		return nil
	}
	msg := "invalid package name " + strictyaml.Quote(name) + ": use 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit"
	if strings.ContainsAny(name, ", ") {
		msg += "; one name per item: write [go, git] or one \"- name\" per line"
	}
	return n.Errorf("%s", msg)
}

func (d *decoder) decodeOption(it *Item, o strictyaml.Pair) error {
	k, v := o.Key, o.Value
	key := k.Raw()
	switch key {
	case optOS:
		list, err := valueList(v, key, osNames, isOS, "linux, darwin or windows (macOS is darwin)")
		it.OS = list
		return err
	case optArch:
		list, err := valueList(v, key, archNames, isArch, "amd64, arm64, 386, arm or riscv64")
		it.Arch = list
		return err
	case optDistro:
		list, err := valueList(v, key, nil, validDistro, "an os-release ID such as ubuntu or fedora (1-32 lower-case letters, digits, '.', '_', '-')")
		it.Distro = list
		return err
	case optVia:
		return decodeVia(it, v)
	case optVersion:
		return k.Errorf("version pinning is not supported; remove %s from %s", optVersion, it.Name)
	case optBinaries:
		if d.public {
			return d.publicRefusal(k, it.Name)
		}
		list, err := v.AsStrings()
		if err != nil {
			return err
		}
		for i, b := range list {
			if err := pkgid.CheckBinary(b); err != nil {
				return v.Items()[i].Errorf("%v", err)
			}
		}
		it.Binaries = list
		return nil
	}
	m := pkgid.Manager(key)
	switch {
	case pkgid.Known(m):
	case pkgid.Reserved(m):
		return k.Errorf("%s cannot be used: %s", strictyaml.Quote(key), reservedReason(key))
	default:
		return strictyaml.UnknownKey(k, optionKeys)
	}
	if d.public {
		return d.publicRefusal(k, it.Name)
	}
	mp, err := decodeMapping(m, v)
	if err != nil {
		return err
	}
	if it.Map == nil {
		it.Map = map[pkgid.Manager]Mapping{}
	}
	it.Map[m] = mp
	return nil
}

// publicRefusal is the error for a mapping or binaries under the Public
// rules; it names envmgr packages adopt when the cause is the file's origin.
func (d *decoder) publicRefusal(k *strictyaml.Node, name string) error {
	what := "a manager id"
	if k.Raw() == optBinaries {
		what = "binaries"
	}
	if d.origin != nil {
		return k.Errorf("%s for %s is not allowed: this file is a copy of someone else's setup (origin %s), which may use catalog names only; to make the copy your own, run envmgr packages adopt", what, name, strictyaml.Quote(d.origin.Ref))
	}
	return k.Errorf("%s for %s is not allowed in someone else's package file, which may use catalog names only", what, name)
}

func decodeVia(it *Item, v *strictyaml.Node) error {
	s, err := v.AsString()
	if err != nil {
		return err
	}
	m := pkgid.Manager(s)
	switch {
	case pkgid.Known(m):
		it.Via = m
		return nil
	case s == tokenRelease:
		return v.Errorf("via: release is not supported in version %d package files", SupportedVersion)
	case pkgid.Reserved(m):
		return v.Errorf("%s cannot be used: %s", strictyaml.Quote(s), reservedReason(s))
	}
	var names []string
	for _, k := range pkgid.All() {
		names = append(names, string(k))
	}
	msg := strictyaml.Quote(s) + " is not a manager"
	if sug := strictyaml.Suggest(s, names); sug != "" {
		msg += "; did you mean " + strictyaml.Quote(sug) + "?"
	}
	return v.Errorf("%s (a newer envmgr may support it)", msg)
}

// decodeMapping reads an id, or {id, bucket}; scoop needs the bucket form.
func decodeMapping(m pkgid.Manager, v *strictyaml.Node) (Mapping, error) {
	// The id is checked first, so that a bucket hint never suggests a value
	// that is still invalid.
	var idNode, bucketNode *strictyaml.Node
	switch v.Kind() {
	case strictyaml.Scalar:
		idNode = v
	case strictyaml.Mapping:
		if err := v.CheckKeys("id", "bucket"); err != nil {
			return Mapping{}, err
		}
		if idNode = v.Get("id"); idNode == nil {
			return Mapping{}, v.Errorf("the %s mapping needs id", m)
		}
		bucketNode = v.Get("bucket")
	default:
		return Mapping{}, v.Errorf("a %s mapping is an id or {id: ..., bucket: ...}, found a list", m)
	}
	id, err := idNode.AsString()
	if err != nil {
		return Mapping{}, err
	}
	if err := pkgid.CheckID(m, id); err != nil {
		return Mapping{}, idNode.Errorf("%v", err)
	}
	if reason, denied := pkgid.Denied(m, id); denied {
		return Mapping{}, idNode.Errorf("%s id %s is on envmgr's deny list: %s", m, strictyaml.Quote(id), reason)
	}
	mp := Mapping{ID: id}
	switch {
	case m == pkgid.Scoop && bucketNode == nil:
		return Mapping{}, v.Errorf("scoop needs a bucket: write scoop: {id: %s, bucket: main}", strictyaml.Quote(id))
	case m != pkgid.Scoop && bucketNode != nil:
		return Mapping{}, bucketNode.Errorf("a bucket is for scoop only, not %s", m)
	case bucketNode != nil:
		bucket, err := bucketNode.AsString()
		if err != nil {
			return Mapping{}, err
		}
		if err := pkgid.CheckBucket(bucket); err != nil {
			return Mapping{}, bucketNode.Errorf("%v", err)
		}
		mp.Bucket = bucket
	}
	return mp, nil
}

// valueList reads a non-empty list of filter values.
func valueList(v *strictyaml.Node, key string, names []string, ok func(string) bool, want string) ([]string, error) {
	if v.Kind() != strictyaml.Sequence {
		return nil, v.Errorf("%s is a list, such as %s: [%s], found %s", key, key, exampleValue(key), found(v))
	}
	list, err := v.AsStrings()
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, v.Errorf("%s is an empty list, which matches no machine; list at least one value or remove %s", key, key)
	}
	items := v.Items()
	for i, s := range list {
		if ok(s) {
			continue
		}
		msg := strictyaml.Quote(s) + " is not a valid " + key + " value: use " + want
		if sug := strictyaml.Suggest(s, names); sug != "" {
			msg += "; did you mean " + strictyaml.Quote(sug) + "?"
		}
		return nil, items[i].Errorf("%s", msg)
	}
	return list, nil
}

func exampleValue(key string) string {
	switch key {
	case optOS:
		return "linux, darwin"
	case optArch:
		return "amd64"
	}
	return "ubuntu"
}

func isOS(s string) bool   { return contains(osNames, s) }
func isArch(s string) bool { return contains(archNames, s) }

// validDistro is the distro value rule of section 4.1.
func validDistro(v string) bool {
	if len(v) < 1 || len(v) > 32 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// found names what a node is, for "found X" in messages; file text is
// quoted.
func found(n *strictyaml.Node) string {
	if n.Kind() != strictyaml.Scalar {
		return n.Kind().String()
	}
	if n.IsNull() && n.Raw() == "" && !n.Quoted() {
		return "no value"
	}
	return strictyaml.Quote(n.Raw())
}
