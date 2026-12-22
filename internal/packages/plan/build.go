package plan

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// ErrInvalidInput is matched (errors.Is) by every error Build returns: the
// input holds something the readers should have refused (an invalid or
// denied id, a mapping in a Public file, an unknown prefer token, ...). Build
// refuses the whole plan rather than plan around it.
var ErrInvalidInput = errors.New("invalid plan input")

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, a...))
}

// Supported package file version.
const fileVersion = 1

// defaults are the OS default manager orders (section 3.4).
var defaults = map[string][]string{
	"linux":   {tokenNative, string(pkgid.Nix), string(pkgid.Flatpak), string(pkgid.Brew)},
	"darwin":  {string(pkgid.Brew)},
	"windows": {string(pkgid.Winget), string(pkgid.Scoop), string(pkgid.Choco)},
}

// prefer tokens besides manager keys.
const (
	tokenNative  = "native"  // the distribution's manager, Linux only
	tokenRelease = "release" // accepted and ignored, permanently (4.4)
)

// natives are the distributions' own managers and the os-release families
// they serve (section 3.3; the same table as platform's detection).
var natives = []struct {
	m        pkgid.Manager
	families []string
}{
	{pkgid.Apt, []string{"debian", "ubuntu"}},
	{pkgid.Dnf, []string{"fedora", "rhel", "centos"}},
	{pkgid.Pacman, []string{"arch"}},
}

// allowedCatalogBuckets: a catalog may only use these scoop buckets (4.3).
var allowedCatalogBuckets = map[string]bool{"main": true, "extras": true}

// Build plans every item of in (section 3.4). It is pure; see the package
// documentation. Entries follow the order of in.Items.
func Build(in Input) (Plan, error) {
	if boot, ok := bootstrapInput(in); ok {
		p, err := build(boot)
		if err != nil {
			return Plan{}, err
		}
		if p.usesPending() {
			first, err := bootstrapEntries(in)
			if err != nil {
				return Plan{}, err
			}
			p.Entries = append(first, p.Entries...)
			return p, nil
		}
	}
	return build(in)
}

func build(in Input) (Plan, error) {
	b := &builder{in: in}
	if err := b.check(); err != nil {
		return Plan{}, err
	}
	p := Plan{
		Machine:      in.Machine,
		Simulated:    in.Simulated,
		ThirdParty:   in.File != nil && !b.private,
		LocalCatalog: in.LocalCatalog,
		FileOrigin:   in.FileOrigin,
		FilePath:     in.FilePath,
		FileHash:     in.FileHash,
		RepoFile:     in.RepoFile,
		Managers:     append([]platform.ManagerInfo(nil), in.Managers...),
		Catalog:      CatalogInfo{ID: in.Catalog.ID, Revision: in.Catalog.Revision},
	}
	if in.File != nil && in.File.Origin != nil && p.FileOrigin.Ref == "" {
		// The file's own origin key names the setup when the caller does not.
		p.FileOrigin.Ref = in.File.Origin.Ref
		p.FileOrigin.OwnerID = in.File.Origin.OwnerID
	}
	b.order = b.candidateOrder()
	for _, it := range in.Items {
		e, err := b.entry(it)
		if err != nil {
			return Plan{}, err
		}
		p.Entries = append(p.Entries, e)
	}
	return p, nil
}

type builder struct {
	in      Input
	private bool            // the file's effective policy is Private
	order   []pkgid.Manager // candidate order of step 4, before usability
}

// check validates the input; anything suspect refuses the whole plan.
func (b *builder) check() error {
	in := b.in
	if in.Catalog == nil {
		return invalidf("no catalog")
	}
	if in.Machine.OS == "" {
		return invalidf("no machine OS")
	}
	if err := in.Mode.Check(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if in.FileHash != "" && !isHexHash(in.FileHash) {
		return invalidf("file hash %s is not a sha256 hex digest", quote(in.FileHash))
	}
	seenMgr := map[pkgid.Manager]bool{}
	for _, info := range in.Managers {
		if !pkgid.Known(info.Manager) && !pkgid.Reserved(info.Manager) {
			return invalidf("manager %s is not known", quote(string(info.Manager)))
		}
		if seenMgr[info.Manager] {
			return invalidf("manager %s is listed twice", info.Manager)
		}
		seenMgr[info.Manager] = true
		if err := checkManagerOS(info, in.Machine.OS); err != nil {
			return err
		}
	}
	if f := in.File; f != nil {
		if f.Version != fileVersion {
			return invalidf("package file version %d is not supported (this envmgr reads version %d)", f.Version, fileVersion)
		}
		// Only an explicit Private without an origin key is Private; any
		// other value, known or not, is Public.
		b.private = f.Effective == pkgfile.Private && f.Origin == nil
		if err := checkPrefer(f.Prefer); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, it := range in.Items {
		if err := b.checkItem(it); err != nil {
			return err
		}
		if seen[it.Name] {
			return invalidf("package %s is listed twice", it.Name)
		}
		seen[it.Name] = true
	}
	return nil
}

// osManagers are the managers platform.DetectManagers can report usable on
// each OS. Any other OS has none.
var osManagers = map[string]map[pkgid.Manager]bool{
	"linux":   {pkgid.Apt: true, pkgid.Dnf: true, pkgid.Pacman: true, pkgid.Brew: true, pkgid.Nix: true, pkgid.Flatpak: true},
	"darwin":  {pkgid.Brew: true, pkgid.BrewCask: true, pkgid.Nix: true},
	"windows": {pkgid.Winget: true, pkgid.Scoop: true, pkgid.Choco: true},
}

// checkManagerOS refuses a manager the machine's OS cannot have
// (settlement S7): apt or brew on Windows, winget on Linux, brew-cask
// outside macOS, zypper or apk at all, any manager on an OS envmgr does not
// manage packages on. Only usable entries (or entries with a path) are
// judged: detection lists not-usable managers with a reason on any OS (every
// manager on Termux and unsupported systems), and those are never run.
func checkManagerOS(info platform.ManagerInfo, goos string) error {
	if (info.Usable || info.Path != "") && !osManagers[goos][info.Manager] {
		return invalidf("manager %s cannot be used on %s", info.Manager, quote(goos))
	}
	return nil
}

func isHexHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func checkPrefer(prefer map[string][]string) error {
	for _, os := range sortedKeys(prefer) {
		if _, ok := defaults[os]; !ok {
			return invalidf("prefer: %s is not linux, darwin or windows", quote(os))
		}
		for _, tok := range prefer[os] {
			switch {
			case tok == tokenNative, tok == tokenRelease:
			case pkgid.Known(pkgid.Manager(tok)):
			default:
				return invalidf("prefer %s: %s is not a manager, native or release", os, quote(tok))
			}
		}
	}
	return nil
}

var (
	validOS   = map[string]bool{"linux": true, "darwin": true, "windows": true}
	validArch = map[string]bool{"amd64": true, "arm64": true, "386": true, "arm": true, "riscv64": true}
)

func (b *builder) checkItem(it pkgfile.Item) error {
	if !pkgid.ValidName(it.Name) {
		return invalidf("package name %s is not valid", quote(it.Name))
	}
	where := "package " + it.Name
	if err := checkList(where, "os", it.OS, func(v string) bool { return validOS[v] }); err != nil {
		return err
	}
	if err := checkList(where, "arch", it.Arch, func(v string) bool { return validArch[v] }); err != nil {
		return err
	}
	if err := checkList(where, "distro", it.Distro, validDistro); err != nil {
		return err
	}
	if it.Via != "" && !pkgid.Known(it.Via) {
		return invalidf("%s: via %s is not a manager this envmgr can use", where, quote(string(it.Via)))
	}
	if (len(it.Map) > 0 || it.Binaries != nil) && !b.private {
		if b.in.File == nil {
			return invalidf("%s: mappings and binaries need a package file", where)
		}
		return invalidf("%s: mappings and binaries are not allowed in someone else's file (envmgr packages adopt makes a copy your own)", where)
	}
	for _, m := range sortedManagersOf(it.Map) {
		mp := it.Map[m]
		if err := pkgid.CheckID(m, mp.ID); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidInput, where, err)
		}
		if reason, denied := pkgid.Denied(m, mp.ID); denied {
			return invalidf("%s: %s id %s is on envmgr's deny list: %s", where, m, quote(mp.ID), reason)
		}
		if m == pkgid.Scoop {
			if err := pkgid.CheckBucket(mp.Bucket); err != nil {
				return fmt.Errorf("%w: %s: %v", ErrInvalidInput, where, err)
			}
		} else if mp.Bucket != "" {
			return invalidf("%s: a bucket is for scoop only, not %s", where, m)
		}
	}
	for _, bin := range it.Binaries {
		if err := pkgid.CheckBinary(bin); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidInput, where, err)
		}
	}
	return nil
}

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

func checkList(where, key string, list []string, ok func(string) bool) error {
	if list != nil && len(list) == 0 {
		return invalidf("%s: %s is an empty list", where, key)
	}
	for _, v := range list {
		if !ok(v) {
			return invalidf("%s: %s value %s is not valid", where, key, quote(v))
		}
	}
	return nil
}

// candidateOrder is step 4 before usability: prefer[os], then the OS
// default, expanded (native, brew = formula then cask, release ignored) and
// without repeats. An OS with no default (unsupported) gets every manager,
// so that its entries can say why none can be used.
func (b *builder) candidateOrder() []pkgid.Manager {
	os := b.in.Machine.OS
	def, known := defaults[os]
	var toks []string
	if b.in.File != nil {
		toks = append(toks, b.in.File.Prefer[os]...)
	}
	toks = append(toks, def...)
	if !known {
		for _, m := range pkgid.All() {
			toks = append(toks, string(m))
		}
	}
	var out []pkgid.Manager
	seen := map[pkgid.Manager]bool{}
	add := func(m pkgid.Manager) {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, t := range toks {
		switch t {
		case tokenRelease:
		case tokenNative:
			if os == "linux" {
				for _, m := range b.nativeManagers() {
					add(m)
				}
			}
		case string(pkgid.Brew):
			add(pkgid.Brew)
			add(pkgid.BrewCask)
		default:
			add(pkgid.Manager(t))
		}
	}
	return out
}

// nativeManagers are the native managers whose family matches the distro
// (ID or any ID_LIKE entry), usable or not.
func (b *builder) nativeManagers() []pkgid.Manager {
	d := b.in.Machine.Distro
	var out []pkgid.Manager
	for _, n := range natives {
		for _, f := range n.families {
			if d.ID == f || contains(d.IDLike, f) {
				out = append(out, n.m)
				break
			}
		}
	}
	return out
}

// info returns the detected manager m, and whether it is listed at all.
func (b *builder) info(m pkgid.Manager) (platform.ManagerInfo, bool) {
	for _, i := range b.in.Managers {
		if i.Manager == m {
			return i, true
		}
	}
	return platform.ManagerInfo{}, false
}

func usable(i platform.ManagerInfo) bool { return i.Usable && i.Path != "" }

// candidate is a source on one manager, tried in order.
type candidate struct {
	m      pkgid.Manager
	src    catalog.Source
	source string // SourceCatalog or SourceFile
	bins   []string
}

// miss is why a candidate with a source could not be used: the manager is
// missing and could be installed (howTo), or cannot be used for another
// reason (why), or the command could not be built (text, used as it is).
type miss struct {
	m     pkgid.Manager
	howTo string
	why   string
	text  string
}

func (b *builder) entry(it pkgfile.Item) (Entry, error) {
	e := Entry{Name: it.Name}
	pkg, inCatalog := b.in.Catalog.Packages[it.Name]

	// A name in neither the catalog nor a mapping is unknown, even when its
	// filters would skip it, so that a typo shows on every machine.
	if !inCatalog && len(it.Map) == 0 {
		e.Status = Unknown
		e.Reason = "not in the catalog or your file"
		if b.in.File == nil {
			e.Reason = "not in the catalog"
		}
		if s := suggest(it.Name, b.in.Catalog); len(s) > 0 {
			e.Reason += "; did you mean " + strings.Join(s, " or ") + "?"
		}
		return e, nil
	}
	// Step 1: the item's own filters.
	if !b.itemMatches(it) {
		e.Status = Skipped
		e.Reason = "limited to " + describeFilters(it) + " in the file"
		return e, nil
	}
	manuals := b.matchingManuals(pkg)

	var chosen *candidate
	var cmd manager.Command
	var misses []miss
	try := func(c candidate) (bool, error) {
		info, listed := b.info(c.m)
		if !listed {
			return false, nil
		}
		if !usable(info) {
			misses = append(misses, b.missFor(info))
			return false, nil
		}
		if c.m == pkgid.Scoop && !manager.HasBucket(info, c.src.Bucket) {
			how := "add it yourself"
			if allowedCatalogBuckets[c.src.Bucket] {
				how = fmt.Sprintf("run `scoop bucket add %s` yourself", c.src.Bucket)
			}
			misses = append(misses, miss{m: c.m, text: fmt.Sprintf("needs the scoop bucket %s, which is not added: %s", c.src.Bucket, how)})
			return false, nil
		}
		d, err := manager.For(c.m, b.in.Drivers)
		if err != nil {
			return false, fmt.Errorf("%w: package %s: %v", ErrInvalidInput, it.Name, err)
		}
		got, err := d.Install(info, c.src, b.in.Mode)
		switch {
		case errors.Is(err, manager.ErrUnavailable):
			misses = append(misses, miss{m: c.m, text: fmt.Sprintf("%s cannot be used here: %v", c.m, err)})
			return false, nil
		case err != nil:
			return false, fmt.Errorf("%w: package %s: %v", ErrInvalidInput, it.Name, err)
		}
		chosen, cmd = &c, got
		return true, nil
	}

	cands, err := b.candidates(it, pkg)
	if err != nil {
		return Entry{}, err
	}
	if it.Via != "" {
		// Step 2: only that manager, no fallback.
		e.Manager = it.Via
		info, listed := b.info(it.Via)
		switch {
		case !listed:
			e.Status = Blocked
			e.Reason = fmt.Sprintf(viaSaid(it)+", but %s cannot be used on %s", it.Via, b.in.Machine.OS)
			if it.OS == nil && b.in.File != nil {
				e.Reason += "; limit the item with os: if it is for another system"
			}
			e.Manual = manuals
			return e, nil
		case len(cands) == 0:
			e.Status = Blocked
			e.Reason = fmt.Sprintf(viaSaid(it)+", but there is no %s source for this machine", it.Via)
			if u := b.unmatched(it, pkg); len(u) > 0 {
				e.Reason = fmt.Sprintf(viaSaid(it)+", but %s", strings.Join(u, "; "))
			}
			e.Manual = manuals
			return e, nil
		case !usable(info):
			e.Status = Blocked
			e.Reason = fmt.Sprintf(viaSaid(it)+", but %s cannot be used here: %s", it.Via, info.Why)
			e.HowTo = info.HowTo
			e.Manual = manuals
			return e, nil
		}
	}
	for _, c := range cands {
		ok, err := try(c)
		if err != nil {
			return Entry{}, err
		}
		if ok {
			break
		}
	}

	if chosen != nil {
		if path, ok := b.present(it.Name, chosen.bins); ok {
			e.Status, e.FoundAt, e.Reason = Present, path, "found at "+path
			return e, nil
		}
		c := cmd
		e.Status = Install
		e.Manager, e.ID, e.Bucket, e.Source = chosen.m, chosen.src.ID, chosen.src.Bucket, chosen.source
		e.Action = &Action{Kind: ActionCommand, Command: &c}
		return e, nil
	}

	// Step 6: nothing can be installed here.
	if path, ok := b.present(it.Name, defaultBinaries(it, pkg)); ok {
		e.Status, e.FoundAt, e.Reason = Present, path, "found at "+path
		return e, nil
	}
	// Usable managers whose catalog entries all have a when that this
	// machine does not meet: said first, so the reason never hides why a
	// working manager was not used.
	unmatched := strings.Join(b.unmatched(it, pkg), "; ")
	if len(misses) > 0 {
		e.Status = Blocked
		e.Reason, e.HowTo = describeMisses(misses)
		if unmatched != "" {
			e.Reason = unmatched + "; " + e.Reason
		}
		if it.Via != "" {
			e.Reason = fmt.Sprintf(viaSaid(it)+", but %s", e.Reason)
		}
		e.Manual = manuals
		return e, nil
	}
	e.Status = Manual
	switch {
	case len(manuals) > 0:
		e.Reason = ReasonNotRun
		if unmatched != "" {
			e.Reason = unmatched + "; " + ReasonNotRun
		}
		e.Manual = manuals
	case len(pkg.NeedsNewer) > 0:
		e.Reason = strings.Join(pkg.NeedsNewer, "; ")
		if unmatched != "" {
			e.Reason += "; " + unmatched
		}
	case unmatched != "":
		e.Reason = unmatched
	default:
		e.Reason = "no source known for this machine"
	}
	return e, nil
}

// ReasonNotRun is the reason of a manual entry whose catalog notes say what
// to do.
const ReasonNotRun = "not run by envmgr"

// unmatched describes the managers that are usable here and would be
// candidates for it (its via, or the candidate order, without the managers
// the file maps: a mapping replaces the catalog source), whose catalog
// entries for the package exist but none has a when this machine meets.
// It names the manager and which kinds of condition did not match (os,
// arch, distro, distro version), and claims nothing more: not that the
// manager has no such package. Every word comes from fixed text or a
// manager key, so it is safe for a terminal.
func (b *builder) unmatched(it pkgfile.Item, pkg catalog.Package) []string {
	var managers []pkgid.Manager
	if it.Via != "" {
		if _, mapped := it.Map[it.Via]; !mapped {
			managers = []pkgid.Manager{it.Via}
		}
	} else {
		for _, m := range b.order {
			if _, mapped := it.Map[m]; !mapped {
				managers = append(managers, m)
			}
		}
	}
	var out []string
	for _, m := range managers {
		list := pkg.Sources[m]
		if len(list) == 0 {
			continue
		}
		if info, listed := b.info(m); !listed || !usable(info) {
			continue
		}
		if _, ok := firstMatching(b, list); ok {
			continue // a variant applies: it was tried, or skipped for its own reason
		}
		failed := map[string]bool{}
		for _, s := range list {
			for _, c := range b.failedConditions(s.When) {
				failed[c] = true
			}
		}
		var conds []string
		for _, c := range conditionOrder {
			if failed[c] {
				conds = append(conds, c)
			}
		}
		text := fmt.Sprintf("the catalog has no %s entry for this machine", m)
		if len(conds) > 0 {
			text += fmt.Sprintf(" (its %s entries are limited by %s)", m, strings.Join(conds, ", "))
		}
		out = append(out, text)
	}
	return out
}

// conditionOrder names the parts of a when, in the order they are shown.
var conditionOrder = []string{"os", "arch", "distro", "distro version"}

// failedConditions lists the parts of w this machine does not meet.
func (b *builder) failedConditions(w catalog.When) []string {
	m := b.in.Machine
	var out []string
	if !listMatches(w.OS, m.OS) {
		out = append(out, "os")
	}
	if !listMatches(w.Arch, m.Arch) {
		out = append(out, "arch")
	}
	if !distroMatches(w.Distro, m) {
		out = append(out, "distro")
	}
	if w.MinVersion != nil && !minVersionMatches(w.MinVersion, m) {
		out = append(out, "distro version")
	}
	return out
}

// candidates lists, in order, every source that may be tried for it: with
// via, that manager only (mapping, else catalog); otherwise the file's
// mappings (step 3) in candidate order, then the catalog sources (steps 4
// and 5) of managers the file did not map. Catalog sources are the first
// variant whose when matches; a denied variant or one with a requires
// token is not used.
func (b *builder) candidates(it pkgfile.Item, pkg catalog.Package) ([]candidate, error) {
	var out []candidate
	addMapping := func(m pkgid.Manager) {
		mp := it.Map[m]
		bins := it.Binaries
		if bins == nil {
			bins = pkg.Binaries
		}
		out = append(out, candidate{m: m, src: catalog.Source{ID: mp.ID, Bucket: mp.Bucket}, source: SourceFile, bins: bins})
	}
	addCatalog := func(m pkgid.Manager) error {
		src, ok := firstMatching(b, pkg.Sources[m])
		if !ok {
			return nil
		}
		if _, denied := pkgid.Denied(m, src.ID); denied || len(src.Requires) > 0 {
			return nil
		}
		if m == pkgid.Scoop && !allowedCatalogBuckets[src.Bucket] {
			return invalidf("package %s: the catalog's scoop bucket %s is not main or extras", it.Name, quote(src.Bucket))
		}
		bins := it.Binaries
		if bins == nil {
			bins = src.Binaries
		}
		if bins == nil {
			bins = pkg.Binaries
		}
		out = append(out, candidate{m: m, src: src, source: SourceCatalog, bins: bins})
		return nil
	}
	if it.Via != "" {
		if _, ok := it.Map[it.Via]; ok {
			addMapping(it.Via)
			return out, nil
		}
		return out, addCatalog(it.Via)
	}
	for _, m := range b.mappingOrder(it.Map) {
		addMapping(m)
	}
	for _, m := range b.order {
		if _, mapped := it.Map[m]; mapped {
			continue // a mapping replaces the catalog source for its manager
		}
		if err := addCatalog(m); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// mappingOrder: mapped managers in candidate order, then any other mapped
// manager in pkgid.All order.
func (b *builder) mappingOrder(mp map[pkgid.Manager]pkgfile.Mapping) []pkgid.Manager {
	var out []pkgid.Manager
	seen := map[pkgid.Manager]bool{}
	for _, m := range b.order {
		if _, ok := mp[m]; ok {
			out = append(out, m)
			seen[m] = true
		}
	}
	for _, m := range pkgid.All() {
		if _, ok := mp[m]; ok && !seen[m] {
			out = append(out, m)
		}
	}
	return out
}

func (b *builder) missFor(info platform.ManagerInfo) miss {
	if info.HowTo != "" {
		return miss{m: info.Manager, howTo: info.HowTo}
	}
	why := info.Why
	if why == "" {
		why = "not usable"
	}
	return miss{m: info.Manager, why: why}
}

// describeMisses: "needs nix or brew; neither is installed", then managers
// that cannot be used, grouped by reason, then other texts; and the official
// URLs of the missing managers. Order is the candidate order.
func describeMisses(misses []miss) (reason, howTo string) {
	var names, urls, whys, texts []string
	byWhy := map[string][]string{}
	seen := map[string]bool{}
	once := func(key string) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	for _, m := range misses {
		name := string(m.m)
		if m.m == pkgid.BrewCask {
			name = string(pkgid.Brew) // the same program
		}
		switch {
		case m.howTo != "":
			if once("name\x00" + name) {
				names = append(names, name)
			}
			if once("url\x00" + m.howTo) {
				urls = append(urls, m.howTo)
			}
		case m.why != "":
			if _, ok := byWhy[m.why]; !ok {
				whys = append(whys, m.why)
			}
			if once("why\x00" + m.why + "\x00" + name) {
				byWhy[m.why] = append(byWhy[m.why], name)
			}
		default:
			if once("text\x00" + m.text) {
				texts = append(texts, m.text)
			}
		}
	}
	var parts []string
	if len(names) > 0 {
		switch len(names) {
		case 1:
			parts = append(parts, fmt.Sprintf("needs %s, which is not installed", names[0]))
		case 2:
			parts = append(parts, fmt.Sprintf("needs %s or %s; neither is installed", names[0], names[1]))
		default:
			parts = append(parts, fmt.Sprintf("needs %s or %s; none is installed", strings.Join(names[:len(names)-1], ", "), names[len(names)-1]))
		}
	}
	for _, w := range whys {
		parts = append(parts, fmt.Sprintf("%s cannot be used here: %s", strings.Join(byWhy[w], ", "), w))
	}
	parts = append(parts, texts...)
	return strings.Join(parts, "; "), strings.Join(urls, ", ")
}

// present asks Presence, unless the machine is simulated or there is no
// binary to look for.
func (b *builder) present(name string, bins []string) (string, bool) {
	if b.in.Simulated || b.in.Presence == nil || len(bins) == 0 {
		return "", false
	}
	return b.in.Presence.Find(name, append([]string(nil), bins...))
}

func defaultBinaries(it pkgfile.Item, pkg catalog.Package) []string {
	if it.Binaries != nil {
		return it.Binaries
	}
	return pkg.Binaries
}

func (b *builder) matchingManuals(pkg catalog.Package) []catalog.Manual {
	var out []catalog.Manual
	for _, m := range pkg.Manual {
		if b.whenMatches(m.When) {
			out = append(out, m)
		}
	}
	return out
}

// firstMatching returns the first variant whose when matches: first match
// wins, whatever comes after it.
func firstMatching(b *builder, list []catalog.Source) (catalog.Source, bool) {
	for _, s := range list {
		if b.whenMatches(s.When) {
			return s, true
		}
	}
	return catalog.Source{}, false
}

func describeFilters(it pkgfile.Item) string {
	var parts []string
	if it.OS != nil {
		parts = append(parts, strings.Join(it.OS, " or "))
	}
	if it.Arch != nil {
		parts = append(parts, strings.Join(it.Arch, " or "))
	}
	if it.Distro != nil {
		parts = append(parts, "distro "+strings.Join(it.Distro, " or "))
	}
	return strings.Join(parts, ", ")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedManagersOf(m map[pkgid.Manager]pkgfile.Mapping) []pkgid.Manager {
	out := make([]pkgid.Manager, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// viaSaid names where an item's via came from: the package file (an item
// with a line), else the request (secrets install --via, packages install
// <name> --via). It is plain text: Via is a known manager key.
func viaSaid(it pkgfile.Item) string {
	if it.Line > 0 {
		return "the file says via " + string(it.Via)
	}
	return "via " + string(it.Via) + " was chosen"
}
