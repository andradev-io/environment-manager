package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Phase F, sections 3, 5 and 11 (test groups 3 and 5): the binding helpers
// the child side builds on. CurrentBindingID is the binding id of parent.json
// read again now ("" only when this machine has no binding; a file that cannot
// be read or is malformed is an error, so it never cancels open requests as a
// binding change); AllowedNow is the agent's per-cap allowance check,
// exported; PackagesStore is the request store of the agent folder wired to
// both. Every test works in t.TempDir(): no real agent folder, binding or
// envmgr home is touched, nothing dials, and a failure message never prints
// a path or a credential.

// The fixed texts of a parent.json that cannot be read and of one that is
// malformed.
const (
	fiUnreadableText = "this machine's parent binding (parent.json in the agent folder) cannot be read"
	fiMalformedText  = "this machine's parent binding (parent.json in the agent folder) is malformed; run `envmgr agent leave` and join again"
)

// fiBinding is a valid binding with a fresh credential. Nothing listens at its
// address: nothing here dials.
func fiBinding() *Binding {
	return &Binding{
		Parent: "parent-test", Addr: "127.0.0.1:7443", Fingerprint: strings.Repeat("ab", 32),
		Credential: randomID(SecretBytes), Name: "kid", Role: RoleReadWrite, Caps: []string{CapInventory},
		EnrolledAt: time.Now().UTC(),
	}
}

// fiAgentDir is a new agent folder, holding b as parent.json unless b is nil.
func fiAgentDir(t *testing.T, b *Binding) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal("cannot make the agent folder")
	}
	if b != nil {
		fiSaveBinding(t, dir, b)
	}
	return dir
}

// fiSaveBinding writes b as parent.json in dir (as join and allow do),
// replacing whatever is there.
func fiSaveBinding(t *testing.T, dir string, b *Binding) {
	t.Helper()
	fiRemoveBinding(t, dir)
	if err := SaveBinding(dir, b); err != nil {
		t.Fatal("cannot save the binding")
	}
}

// fiRemoveBinding removes parent.json from dir (as leave does), also when a
// test put an empty folder in its place.
func fiRemoveBinding(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, bindingFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("cannot remove parent.json")
	}
}

// fiUnreadableBinding puts a folder where parent.json is: it exists, and
// reading it fails.
func fiUnreadableBinding(t *testing.T, dir string) {
	t.Helper()
	fiRemoveBinding(t, dir)
	if err := os.Mkdir(filepath.Join(dir, bindingFile), 0o700); err != nil {
		t.Fatal("cannot put a folder in place of parent.json")
	}
}

// fiWriteBindingFile writes content as parent.json in dir.
func fiWriteBindingFile(t *testing.T, dir string, content []byte) {
	t.Helper()
	fiRemoveBinding(t, dir)
	if err := os.WriteFile(filepath.Join(dir, bindingFile), content, 0o600); err != nil {
		t.Fatal("cannot write parent.json")
	}
}

// fiMalformedBindings are parent.json contents LoadBinding refuses: not JSON,
// and JSON that is not a valid binding (a role, a fingerprint or an address
// it does not know, the packages cap as one the parent granted, a credential
// of the wrong form).
func fiMalformedBindings(t *testing.T) map[string][]byte {
	t.Helper()
	bad := func(mut func(b *Binding)) []byte {
		b := fiBinding()
		mut(b)
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return map[string][]byte{
		"empty":             {},
		"not JSON":          []byte("{not json"),
		"a list":            []byte(`["parent.json"]`),
		"no binding":        []byte(`{}`),
		"unknown role":      bad(func(b *Binding) { b.Role = "root" }),
		"bad fingerprint":   bad(func(b *Binding) { b.Fingerprint = "not-a-fingerprint" }),
		"bad address":       bad(func(b *Binding) { b.Addr = "nowhere" }),
		"packages as grant": bad(func(b *Binding) { b.Caps = []string{CapInventory, CapPackages} }),
		"short credential":  bad(func(b *Binding) { b.Credential = "abc" }),
	}
}

// fiPathFree fails when err is nil or its text names dir, a folder above it
// or any path; it returns the text, which is then safe to print.
func fiPathFree(t *testing.T, what string, err error, dir string) string {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error", what)
	}
	text := err.Error()
	if strings.Contains(text, dir) || strings.Contains(text, filepath.Dir(dir)) || strings.ContainsAny(text, `/\`) {
		t.Fatalf("%s: the error text names a path (not printed)", what)
	}
	return text
}

// fiErrText is err's text for a failure message, dir masked; a text that
// still names a path is not printed.
func fiErrText(err error, dir string) string {
	if err == nil {
		return "<nil>"
	}
	text := err.Error()
	if dir != "" {
		text = strings.ReplaceAll(text, dir, "<agent folder>")
	}
	if strings.ContainsAny(strings.NewReplacer(`<agent folder>\`, "", "<agent folder>/", "").Replace(text), `/\`) {
		return "an error whose text names a path (not printed)"
	}
	return text
}

// CurrentBindingID: "" only without a binding; the id of the credential, which
// another credential changes; an error, never "", for a parent.json that
// cannot be read or is malformed.
func TestFiCurrentBindingID(t *testing.T) {
	for name, dir := range map[string]string{
		"no agent folder": filepath.Join(t.TempDir(), "agent"),
		"no parent.json":  fiAgentDir(t, nil),
		"no folder named": "",
	} {
		if id, err := CurrentBindingID(dir); id != "" || err != nil {
			t.Fatalf("%s: %q, %s", name, id, fiErrText(err, dir))
		}
	}

	a := fiBinding()
	dir := fiAgentDir(t, a)
	idA, err := CurrentBindingID(dir)
	if err != nil {
		t.Fatalf("bound: %s", fiErrText(err, dir))
	}
	if idA != pkgrequest.BindingIDOf(a.Credential) || !pkgrequest.ValidBindingID(idA) || strings.Contains(a.Credential, idA) {
		t.Fatalf("bound: the id %q is not the binding id of the credential", idA)
	}
	if again, err := CurrentBindingID(dir); again != idA || err != nil {
		t.Fatalf("read again: %q, %s", again, fiErrText(err, dir))
	}
	// the allowances are not part of the id: allow and deny keep it
	a.setAllowance(CapPackages, time.Now().UTC())
	fiSaveBinding(t, dir, a)
	if got, err := CurrentBindingID(dir); got != idA || err != nil {
		t.Fatalf("after an allow: %q, %s", got, fiErrText(err, dir))
	}

	// a join --force: another credential, another id
	b := fiBinding()
	fiSaveBinding(t, dir, b)
	idB, err := CurrentBindingID(dir)
	if err != nil || idB != pkgrequest.BindingIDOf(b.Credential) || idB == idA {
		t.Fatalf("another credential: %q (was %q), %s", idB, idA, fiErrText(err, dir))
	}

	// a leave: no binding
	fiRemoveBinding(t, dir)
	if id, err := CurrentBindingID(dir); id != "" || err != nil {
		t.Fatalf("after a leave: %q, %s", id, fiErrText(err, dir))
	}

	// cannot be read: an error, never ""
	fiUnreadableBinding(t, dir)
	id, err := CurrentBindingID(dir)
	if err == nil {
		t.Fatalf("an unreadable parent.json gave %q and no error", id)
	}
	if text := fiPathFree(t, "unreadable", err, dir); text != fiUnreadableText {
		t.Fatalf("unreadable: %q", text)
	}
	var pe *fs.PathError
	if id != "" || errors.Is(err, ErrNotBound) || !errors.As(err, &pe) {
		t.Fatalf("unreadable: id %q, not bound %v, cause kept %v", id, errors.Is(err, ErrNotBound), errors.As(err, &pe))
	}

	// malformed: an error, never ""
	for name, raw := range fiMalformedBindings(t) {
		fiWriteBindingFile(t, dir, raw)
		id, err := CurrentBindingID(dir)
		if err == nil {
			t.Fatalf("%s: gave %q and no error", name, id)
		}
		if text := fiPathFree(t, name, err, dir); text != fiMalformedText {
			t.Fatalf("%s: %q", name, text)
		}
		if id != "" || errors.Is(err, ErrNotBound) {
			t.Fatalf("%s: id %q, not bound %v", name, id, errors.Is(err, ErrNotBound))
		}
	}
	var se *json.SyntaxError
	fiWriteBindingFile(t, dir, []byte("{not json"))
	if _, err := CurrentBindingID(dir); !errors.As(err, &se) {
		t.Fatal("not JSON: the decode error is not kept as the cause")
	}
}

// An empty agent folder names no folder: the helpers never read parent.json
// of the current folder, and the store refuses to work without a folder.
func TestFiEmptyAgentFolderNamesNone(t *testing.T) {
	cwd := t.TempDir()
	b := fiBinding()
	b.setAllowance(CapPackages, time.Now().UTC())
	fiSaveBinding(t, cwd, b)
	t.Chdir(cwd)
	if id, err := CurrentBindingID(""); id != "" || err != nil {
		t.Fatalf("CurrentBindingID(\"\") read the current folder: %q, %s", id, fiErrText(err, cwd))
	}
	if ok, err := AllowedNow("", b.Credential, CapPackages); ok || err != nil {
		t.Fatalf("AllowedNow(\"\") read the current folder: %v, %s", ok, fiErrText(err, cwd))
	}
	s := PackagesStore("")
	if _, err := s.List(); err == nil {
		t.Fatal("a store without a folder listed")
	}
	if err := fiNoop(s); err == nil {
		t.Fatal("a store without a folder wrote")
	}
	if fiStoreBytes(t, cwd) != nil {
		t.Fatal("a store without a folder wrote into the current folder")
	}
}

// None of the helpers takes the binding lock: with it held (an allow, a deny,
// a join or a leave in another process) they answer at once and the store
// writes, so a caller may use them while it holds the request-store lock,
// which is never held together with the binding lock.
func TestFiHelpersTakeNoBindingLock(t *testing.T) {
	a := fiBinding()
	a.setAllowance(CapPackages, time.Now().UTC())
	dir := fiAgentDir(t, a)
	unlock, err := lockBinding(dir, time.Second, false)
	if err != nil {
		t.Fatal("cannot take the binding lock")
	}
	defer unlock()
	start := time.Now()
	if id, err := CurrentBindingID(dir); err != nil || id != pkgrequest.BindingIDOf(a.Credential) {
		t.Fatalf("CurrentBindingID with the binding lock held: %q, %s", id, fiErrText(err, dir))
	}
	if ok, err := AllowedNow(dir, a.Credential, CapPackages); err != nil || !ok {
		t.Fatalf("AllowedNow with the binding lock held: %v, %s", ok, fiErrText(err, dir))
	}
	if err := fiNoop(PackagesStore(dir)); err != nil {
		t.Fatalf("a store write with the binding lock held: %s", fiErrText(err, dir))
	}
	if d := time.Since(start); d >= bindingLockWait {
		t.Fatalf("the helpers waited %v with the binding lock held", d)
	}
}

// AllowedNow is the agent's check: the binding's credential and an entry for
// the cap, read again now. An allowance of this binding passes for its cap
// only; one of an older binding, or none, never passes.
func TestFiAllowedNow(t *testing.T) {
	a := fiBinding()
	dir := fiAgentDir(t, a)
	check := func(step string, dir, cred, c string, want bool) {
		t.Helper()
		ok, err := AllowedNow(dir, cred, c)
		if err != nil || ok != want {
			t.Fatalf("%s: AllowedNow(%s) = %v, %s; want %v", step, c, ok, fiErrText(err, dir), want)
		}
		if inner, err := allowedNow(dir, cred, c); inner != ok || err != nil {
			t.Fatalf("%s: AllowedNow(%s) differs from the agent's check", step, c)
		}
	}
	every := []string{CapPackages, CapDotfiles, CapHosts, CapInventory, "", "printers"}
	for _, c := range every {
		check("no allowance", dir, a.Credential, c, false)
	}

	// this binding's allowance, for its cap only
	a.setAllowance(CapPackages, time.Now().UTC())
	fiSaveBinding(t, dir, a)
	for _, c := range every {
		check("packages allowed", dir, a.Credential, c, c == CapPackages)
	}
	a.setAllowance(CapDotfiles, time.Now().UTC())
	fiSaveBinding(t, dir, a)
	for _, c := range every {
		check("both allowed", dir, a.Credential, c, c == CapPackages || c == CapDotfiles)
	}
	a.dropAllowance(CapPackages, nil)
	fiSaveBinding(t, dir, a)
	for _, c := range every {
		check("packages denied", dir, a.Credential, c, c == CapDotfiles)
	}

	// an older binding: a join --force replaced it, and its allowance went
	// with it; the new binding has none until the person allows it again
	a.setAllowance(CapPackages, time.Now().UTC())
	fiSaveBinding(t, dir, a)
	b := fiBinding()
	fiSaveBinding(t, dir, b)
	check("older binding", dir, a.Credential, CapPackages, false)
	check("new binding, no allowance", dir, b.Credential, CapPackages, false)
	b.setAllowance(CapPackages, time.Now().UTC())
	fiSaveBinding(t, dir, b)
	check("new binding allowed", dir, b.Credential, CapPackages, true)
	check("older binding, new allowed", dir, a.Credential, CapPackages, false)
	// a credential the file does not hold never passes, whatever it allows
	check("credential of neither", dir, randomID(SecretBytes), CapPackages, false)

	// nothing to read, or nobody named
	check("no folder named", "", b.Credential, CapPackages, false)
	check("no credential", dir, "", CapPackages, false)
	check("no agent folder", filepath.Join(t.TempDir(), "agent"), b.Credential, CapPackages, false)
	fiRemoveBinding(t, dir)
	check("after a leave", dir, b.Credential, CapPackages, false)

	// cannot be read or malformed: an error, as the agent's check gives one,
	// whose text names no path
	fiUnreadableBinding(t, dir)
	ok, err := AllowedNow(dir, b.Credential, CapPackages)
	if text := fiPathFree(t, "unreadable", err, dir); ok || text != fiUnreadableText {
		t.Fatalf("unreadable: %v %q", ok, text)
	}
	if _, inner := allowedNow(dir, b.Credential, CapPackages); inner == nil {
		t.Fatal("unreadable: the agent's check gave no error")
	}
	for name, raw := range fiMalformedBindings(t) {
		fiWriteBindingFile(t, dir, raw)
		ok, err := AllowedNow(dir, b.Credential, CapPackages)
		if text := fiPathFree(t, name, err, dir); ok || text != fiMalformedText {
			t.Fatalf("%s: %v %q", name, ok, text)
		}
		if _, inner := allowedNow(dir, b.Credential, CapPackages); inner == nil {
			t.Fatalf("%s: the agent's check gave no error", name)
		}
	}
}

// fiRecord is a planning request of binding id, received now.
func fiRecord(id string, now time.Time) pkgrequest.Record {
	return pkgrequest.Record{
		ID: "0123456789abcdef0123456789abcdef", BindingID: id, Rev: 1, State: pkgrequest.StatePlanning,
		Spec: pkgrequest.Spec{Groups: []string{"base"}}, RequestedBy: pkgrequest.RequestedByAdmin,
		ReceivedAt: now, ExpiresAt: now.Add(pkgrequest.Expiry),
	}
}

// fiStoreBytes is the request file of dir (nil when there is none).
func fiStoreBytes(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, pkgrequest.StoreFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal("cannot read the request file")
	}
	return raw
}

// fiState is the stored state/reason of the request (List and Get run no
// sweep and need no binding).
func fiState(t *testing.T, s *pkgrequest.Store) string {
	t.Helper()
	r, err := s.Get("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return r.State + "/" + r.Reason
}

func fiNoop(s *pkgrequest.Store) error {
	return s.Update(func(recs []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) { return recs, nil })
}

// PackagesStore is the store of the agent folder, beside parent.json, its
// binding source CurrentBindingID of that folder and its clock time.Now.
func TestFiPackagesStoreWiring(t *testing.T) {
	a := fiBinding()
	dir := fiAgentDir(t, a)
	s := PackagesStore(dir)
	if s == nil || s.Dir != dir || s.BindingID == nil || s.Now == nil {
		t.Fatal("the store is not the agent folder's, or lacks its binding source or clock")
	}
	if reflect.ValueOf(s.Now).Pointer() != reflect.ValueOf(time.Now).Pointer() {
		t.Fatal("the store's clock is not time.Now")
	}
	before := time.Now()
	if got := s.Now(); got.Before(before) || got.After(time.Now()) {
		t.Fatal("the store's clock is not the current time")
	}
	same := func(step string) {
		t.Helper()
		got, gerr := s.BindingID()
		want, werr := CurrentBindingID(dir)
		if got != want || (gerr == nil) != (werr == nil) || (gerr != nil && gerr.Error() != werr.Error()) {
			t.Fatalf("%s: the store's binding id %q (%s) is not CurrentBindingID's %q (%s)", step, got, fiErrText(gerr, dir), want, fiErrText(werr, dir))
		}
	}
	same("bound")
	if id, _ := s.BindingID(); id != pkgrequest.BindingIDOf(a.Credential) {
		t.Fatal("bound: not the binding's id")
	}
	fiSaveBinding(t, dir, fiBinding())
	same("another binding") // read again on every call
	fiRemoveBinding(t, dir)
	same("no binding")
	fiUnreadableBinding(t, dir)
	same("unreadable")
	fiWriteBindingFile(t, dir, []byte("{not json"))
	same("malformed")

	// the request file goes into the agent folder itself
	fiSaveBinding(t, dir, a)
	id, err := s.BindingID()
	if err != nil {
		t.Fatalf("BindingID: %s", fiErrText(err, dir))
	}
	if err := s.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
		return append(recs, fiRecord(id, now)), nil
	}); err != nil {
		t.Fatalf("store a request: %s", fiErrText(err, dir))
	}
	if fiStoreBytes(t, dir) == nil {
		t.Fatal("the request file is not in the agent folder")
	}
}

// Through the store: a request of the current binding stays open; while
// parent.json cannot be read or is malformed every write fails with the
// store's fixed pkgrequest.ErrBindingUnreadable and nothing written and the request stays open (never cancelled as a binding change);
// a join --force to another parent, or a leave, cancels it (binding_changed)
// at the next write.
func TestFiPackagesStoreSweepsByBinding(t *testing.T) {
	for _, change := range []string{"join --force", "leave"} {
		a := fiBinding()
		dir := fiAgentDir(t, a)
		s := PackagesStore(dir)
		id, err := CurrentBindingID(dir)
		if err != nil {
			t.Fatalf("%s: %s", change, fiErrText(err, dir))
		}
		if err := s.Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
			return append(recs, fiRecord(id, now)), nil
		}); err != nil {
			t.Fatalf("%s: store a request: %s", change, fiErrText(err, dir))
		}
		if err := fiNoop(s); err != nil || fiState(t, s) != "planning/" {
			t.Fatalf("%s: same binding: %s, %s", change, fiState(t, s), fiErrText(err, dir))
		}

		raw := fiStoreBytes(t, dir)
		fiUnreadableBinding(t, dir)
		err = fiNoop(s)
		if text := fiPathFree(t, change+": unreadable", err, dir); text != pkgrequest.ErrBindingUnreadable.Error() || !errors.Is(err, pkgrequest.ErrBindingUnreadable) {
			t.Fatalf("%s: unreadable: %q", change, text)
		}
		if fiState(t, s) != "planning/" || !bytes.Equal(raw, fiStoreBytes(t, dir)) {
			t.Fatalf("%s: a write while parent.json could not be read changed the store (%s)", change, fiState(t, s))
		}
		fiWriteBindingFile(t, dir, []byte(`{"parent":`))
		err = fiNoop(s)
		if text := fiPathFree(t, change+": malformed", err, dir); text != pkgrequest.ErrBindingUnreadable.Error() || !errors.Is(err, pkgrequest.ErrBindingUnreadable) {
			t.Fatalf("%s: malformed: %q", change, text)
		}
		if fiState(t, s) != "planning/" || !bytes.Equal(raw, fiStoreBytes(t, dir)) {
			t.Fatalf("%s: a write while parent.json was malformed changed the store (%s)", change, fiState(t, s))
		}
		fiSaveBinding(t, dir, a)
		if err := fiNoop(s); err != nil || fiState(t, s) != "planning/" {
			t.Fatalf("%s: binding back: %s, %s", change, fiState(t, s), fiErrText(err, dir))
		}

		if change == "join --force" {
			fiSaveBinding(t, dir, fiBinding())
		} else {
			fiRemoveBinding(t, dir)
		}
		if err := fiNoop(s); err != nil {
			t.Fatalf("%s: %s", change, fiErrText(err, dir))
		}
		if got := fiState(t, s); got != pkgrequest.StateCancelled+"/"+pkgrequest.ReasonBindingChanged {
			t.Fatalf("%s: %s, want cancelled/binding_changed", change, got)
		}
	}
}
