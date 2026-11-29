package catalog

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// Limits of section 4.1.
const (
	MaxDescription = 200 // characters
	MaxNote        = 500 // characters
	MaxURLBytes    = 300
	maxHostBytes   = 253
	maxVersionLen  = 32
)

var (
	validOS   = map[string]bool{"linux": true, "darwin": true, "windows": true}
	validArch = map[string]bool{"amd64": true, "arm64": true, "386": true, "arm": true, "riscv64": true}
	distroRe  = regexp.MustCompile(`^[a-z0-9._-]{1,32}$`)
	versionRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)
	labelRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// allowedBuckets are the scoop buckets a catalog may use (section 4.3, source
// policy). A private mapping in a package file may name others.
var allowedBuckets = map[string]bool{"main": true, "extras": true}

// knownRequires are the requires tokens this version understands: none
// (section 4.5). A source, manual entry or package that requires an unknown
// token is skipped as needing a newer envmgr.
var knownRequires = map[string]bool{}

// maxQuoted caps how much of an offending value a message repeats.
const maxQuoted = 64

// quote returns s quoted with Go escapes, shortened when long, so that
// control, bidi and other invisible characters never reach a terminal raw.
func quote(s string) string {
	if len(s) <= maxQuoted {
		return strconv.Quote(s)
	}
	cut := maxQuoted
	// Do not split a UTF-8 sequence (strconv.Quote would show it as \x..,
	// which is safe, but a clean cut reads better).
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return strconv.Quote(s[:cut]) + fmt.Sprintf("... (%d bytes)", len(s))
}

// checkName validates a package name: pkgid.ValidName, and not a Windows
// device name (pkgid.ValidName accepts "con", "nul.x", ...).
func checkName(name string) error {
	if !pkgid.ValidName(name) {
		return fmt.Errorf("invalid package name %s: use 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit, no \"..\"", quote(name))
	}
	if isDeviceName(name) {
		return fmt.Errorf("invalid package name %s: a Windows device name (con, prn, aux, nul, com0-com9, lpt0-lpt9) cannot be a file name", quote(name))
	}
	return nil
}

// isDeviceName reports whether the part of s before the first '.' is a
// reserved Windows device name, case-insensitively (section 4.3).
func isDeviceName(s string) bool {
	base, _, _ := strings.Cut(s, ".")
	base = strings.ToLower(base)
	switch base {
	case "con", "prn", "aux", "nul":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) {
		return base[3] >= '0' && base[3] <= '9'
	}
	return false
}

// fold returns name without '.', '_' and '-': two names with the same fold
// are lookalikes (section 4.3).
func fold(name string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '_', '-':
			return -1
		}
		return r
	}, name)
}

// checkURL applies the URL rule of section 4.1: https only, at most 300
// bytes of printable ASCII, no backslash, no user info, no port (not even a
// bare ':'), and a host that is an ASCII DNS name of two or more labels, none
// starting "xn--", the last starting with a letter, no trailing dot. So IP
// literals in every spelling, internationalized and punycode hosts and
// localhost are refused. The URL is only ever shown.
func checkURL(s string) error {
	bad := func(reason string) error { return fmt.Errorf("invalid URL %s: %s", quote(s), reason) }
	if s == "" {
		return bad("empty")
	}
	if len(s) > MaxURLBytes {
		return bad(fmt.Sprintf("longer than %d bytes", MaxURLBytes))
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c <= ' ' || c >= 0x7f {
			return bad("only printable ASCII without spaces is allowed (percent-encode the rest)")
		}
	}
	if strings.IndexByte(s, '\\') >= 0 {
		return bad("contains a backslash")
	}
	const scheme = "https://"
	if !strings.HasPrefix(s, scheme) {
		return bad("only https:// URLs are allowed")
	}
	rest := s[len(scheme):]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	host := rest[:end]
	if strings.IndexByte(host, '@') >= 0 {
		return bad("user info is not allowed")
	}
	if strings.IndexByte(host, ':') >= 0 {
		return bad("a port is not allowed")
	}
	if err := checkHost(strings.ToLower(host)); err != "" {
		return bad(err)
	}
	// Defence in depth: the standard parser must read the same host, with
	// no user info, port or opaque part.
	u, err := url.Parse(s)
	if err != nil {
		return bad("not a valid URL")
	}
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Port() != "" || u.Host != host {
		return bad("not a plain https URL")
	}
	return nil
}

// checkHost returns why host (lower case) is not an allowed DNS name, or "".
func checkHost(host string) string {
	if host == "" {
		return "no host"
	}
	if len(host) > maxHostBytes {
		return "host name too long"
	}
	if strings.HasSuffix(host, ".") {
		return "the host ends with '.'"
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return "the host must be a DNS name with at least two labels (no localhost, no IP address)"
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return "the host must be an ASCII DNS name: labels of 1-63 letters, digits and '-', not starting or ending with '-'"
		}
		if strings.HasPrefix(l, "xn--") {
			return "internationalized (xn--) host names are not allowed"
		}
	}
	last := labels[len(labels)-1]
	if last[0] < 'a' || last[0] > 'z' {
		return "the last label of the host must start with a letter (no IP address)"
	}
	return ""
}

// checkText validates required or optional display text.
func checkText(field, s string, max int, required bool) error {
	if required && strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if err := pkgid.CheckText(s, max); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

// checkBinaries validates a binaries list.
func checkBinaries(list []string) error {
	for _, b := range list {
		if err := pkgid.CheckBinary(b); err != nil {
			return err
		}
	}
	return nil
}

// checkWhen validates the platform values of a when (section 4.1).
func checkWhen(w When) error {
	if err := checkValues("os", w.OS, func(v string) bool { return validOS[v] }, "linux, darwin or windows"); err != nil {
		return err
	}
	if err := checkValues("arch", w.Arch, func(v string) bool { return validArch[v] }, "amd64, arm64, 386, arm or riscv64"); err != nil {
		return err
	}
	if err := checkValues("distro", w.Distro, distroRe.MatchString, "1-32 lower-case letters, digits, '.', '_' and '-'"); err != nil {
		return err
	}
	if w.MinVersion == nil {
		return nil
	}
	if len(w.MinVersion) == 0 {
		return errors.New("when: minVersion is empty")
	}
	for _, os := range w.OS {
		if os != "linux" {
			return fmt.Errorf("when: minVersion is for linux only, but os lists %s", quote(os))
		}
	}
	keys := make([]string, 0, len(w.MinVersion))
	for k := range w.MinVersion {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := w.MinVersion[k]
		if !distroRe.MatchString(k) {
			return fmt.Errorf("when: minVersion key %s is not a distro ID", quote(k))
		}
		if len(v) > maxVersionLen || !versionRe.MatchString(v) {
			return fmt.Errorf("when: minVersion %s for %s must be numbers separated by '.'", quote(v), k)
		}
	}
	return nil
}

func checkValues(key string, list []string, ok func(string) bool, want string) error {
	if list == nil {
		return nil
	}
	if len(list) == 0 {
		return fmt.Errorf("when: %s is an empty list", key)
	}
	for _, v := range list {
		if !ok(v) {
			return fmt.Errorf("when: %s value %s is not valid: use %s", key, quote(v), want)
		}
	}
	return nil
}

// checkSource validates one source of manager m: id (pkgid.CheckID), the
// deny list, the bucket (scoop only, main or extras), binaries, when and the
// sharedWith names. Requires tokens are not checked here (unknownRequires).
func checkSource(m pkgid.Manager, s Source) error {
	if err := pkgid.CheckID(m, s.ID); err != nil {
		return err
	}
	if reason, denied := pkgid.Denied(m, s.ID); denied {
		return fmt.Errorf("%s id %s is on envmgr's deny list: %s", m, quote(s.ID), reason)
	}
	if m == pkgid.Scoop {
		if s.Bucket == "" {
			return errors.New("a scoop source needs a bucket")
		}
		if err := pkgid.CheckBucket(s.Bucket); err != nil {
			return err
		}
		if !allowedBuckets[s.Bucket] {
			return fmt.Errorf("scoop bucket %s is not allowed in a catalog: use main or extras", quote(s.Bucket))
		}
	} else if s.Bucket != "" {
		return fmt.Errorf("bucket is for scoop only, not %s", m)
	}
	if err := checkBinaries(s.Binaries); err != nil {
		return err
	}
	if err := checkWhen(s.When); err != nil {
		return err
	}
	for _, n := range s.SharedWith {
		if err := checkName(n); err != nil {
			return fmt.Errorf("sharedWith: %w", err)
		}
	}
	return nil
}

// checkManual validates a manual entry: when, a required note and an
// optional URL.
func checkManual(e Manual) error {
	if err := checkWhen(e.When); err != nil {
		return err
	}
	if err := checkText("note", e.Note, MaxNote, true); err != nil {
		return err
	}
	if e.URL != "" {
		if err := checkURL(e.URL); err != nil {
			return err
		}
	}
	return nil
}

// checkPackageFields validates the package-level fields: name, required
// description and homepage, optional repository, binaries.
func checkPackageFields(p Package) error {
	if err := checkName(p.Name); err != nil {
		return err
	}
	if err := checkText("description", p.Description, MaxDescription, true); err != nil {
		return err
	}
	if p.Homepage == "" {
		return errors.New("homepage is required")
	}
	if err := checkURL(p.Homepage); err != nil {
		return fmt.Errorf("homepage: %w", err)
	}
	if p.Repository != "" {
		if err := checkURL(p.Repository); err != nil {
			return fmt.Errorf("repository: %w", err)
		}
	}
	return checkBinaries(p.Binaries)
}

// unknownRequires returns the tokens of list this version does not know.
func unknownRequires(list []string) []string {
	var out []string
	for _, t := range list {
		if !knownRequires[t] {
			out = append(out, t)
		}
	}
	return out
}

// quoteList quotes each value and joins them with ", ".
func quoteList(list []string) string {
	q := make([]string, len(list))
	for i, s := range list {
		q[i] = quote(s)
	}
	return strings.Join(q, ", ")
}
