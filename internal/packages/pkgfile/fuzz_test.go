package pkgfile

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

var fuzzSeeds = []string{
	sample,
	pub,
	StarterExample,
	"version: 1\n" + originLine + "\ngroups:\n  g:\n    - a: {apt: a1, binaries: [a]}\n",
	"version: 1\r\n" + originLine + " # c\r\ngroups: {g: [a]}\r\n",
	"\ufeffversion: 1\n" + originLine + "\ngroups: {g: [a]}",
	"{version: 1, origin: {ref: \"x\"}, groups: {g: [a]}}",
	"---\n" + originLine + "\nversion: 1\ngroups: {g: [a]}\n...\n",
	"version: 1\nprefer: {linux: [native, release], windows: [scoop]}\ngroups:\n  g:\n    - a: {scoop: {id: a, bucket: main}, os: [windows], via: scoop}\n",
	"version: 1\ngroups:\n  g:\n    - a: {apt: gopass}\n",
	"version: 1\nreleases: {}\ngroups: {g: [a]}\n",
	"version: 2\n",
	"version: 1\n\"origin\": {ref: \"hub:a\", ownerId: 9}\ngroups: {g: [a, b, {c: {distro: [ubuntu]}}]}\n",
}

func FuzzParse(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s), true)
		f.Add([]byte(s), false)
	}
	f.Fuzz(func(t *testing.T, data []byte, private bool) {
		p := Public
		if private {
			p = Private
		}
		file, err := Parse(data, p)
		if err != nil {
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error %q does not match ErrInvalid", err)
			}
			if strings.ContainsAny(err.Error(), "\x1b\r\n\u202e") {
				t.Fatalf("raw control in %q", err)
			}
			return
		}
		checkFile(t, file, p)
		if _, err := file.Select(nil, nil); err != nil && strings.ContainsAny(err.Error(), "\x1b\r\n") {
			t.Fatalf("raw control in %q", err)
		}
		// Publishable implies valid under Public.
		if CheckPublishable(data) == nil {
			if _, err := Parse(data, Public); err != nil {
				t.Fatalf("publishable but not public: %v", err)
			}
		}
	})
}

// checkFile asserts every invariant of a parsed file.
func checkFile(t *testing.T, f *File, p Policy) {
	t.Helper()
	if f.Version != SupportedVersion {
		t.Fatalf("version %d", f.Version)
	}
	if f.Origin != nil && f.Effective != Public {
		t.Fatal("origin and not public")
	}
	if f.Effective == Private && p != Private {
		t.Fatal("trust raised")
	}
	if f.Origin != nil && (strings.TrimSpace(f.Origin.Ref) != f.Origin.Ref || f.Origin.Ref == "" || pkgid.CheckText(f.Origin.Ref, maxOriginRef) != nil || f.Origin.OwnerID < 0) {
		t.Fatalf("origin %+v", f.Origin)
	}
	if pkgid.CheckText(f.Description, maxDescription) != nil {
		t.Fatalf("description %q", f.Description)
	}
	for os, toks := range f.Prefer {
		if !isOS(os) {
			t.Fatalf("prefer os %q", os)
		}
		for _, tok := range toks {
			if checkPreferToken(os, tok) != nil {
				t.Fatalf("prefer token %q", tok)
			}
		}
	}
	if len(f.Groups) == 0 || len(f.Groups) > MaxGroups {
		t.Fatalf("%d groups", len(f.Groups))
	}
	n := 0
	for _, g := range f.Groups {
		if !pkgid.ValidName(g.Name) {
			t.Fatalf("group %q", g.Name)
		}
		for _, it := range g.Items {
			n++
			if !pkgid.ValidName(it.Name) || it.Line < 1 {
				t.Fatalf("item %+v", it)
			}
			if f.Effective != Private && (it.Map != nil || it.Binaries != nil) {
				t.Fatalf("public item with mapping or binaries: %+v", it)
			}
			if it.Via != "" && !pkgid.Known(it.Via) {
				t.Fatalf("via %q", it.Via)
			}
			for _, l := range [][]string{it.OS, it.Arch, it.Distro} {
				if l != nil && len(l) == 0 {
					t.Fatal("empty filter list")
				}
			}
			for _, v := range it.OS {
				if !isOS(v) {
					t.Fatalf("os %q", v)
				}
			}
			for _, v := range it.Arch {
				if !isArch(v) {
					t.Fatalf("arch %q", v)
				}
			}
			for _, v := range it.Distro {
				if !validDistro(v) {
					t.Fatalf("distro %q", v)
				}
			}
			for m, mp := range it.Map {
				if err := pkgid.CheckID(m, mp.ID); err != nil {
					t.Fatalf("surviving id: %v", err)
				}
				if _, denied := pkgid.Denied(m, mp.ID); denied {
					t.Fatalf("denied id %s %q survived", m, mp.ID)
				}
				if (m == pkgid.Scoop) != (mp.Bucket != "") {
					t.Fatalf("bucket %+v for %s", mp, m)
				}
				if m == pkgid.Scoop && pkgid.CheckBucket(mp.Bucket) != nil {
					t.Fatalf("bucket %q", mp.Bucket)
				}
			}
			for _, b := range it.Binaries {
				if pkgid.CheckBinary(b) != nil {
					t.Fatalf("binary %q", b)
				}
			}
		}
	}
	if n > MaxItems {
		t.Fatalf("%d items", n)
	}
}

func FuzzAdopt(f *testing.F) {
	for _, s := range fuzzSeeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		in := bytes.Clone(data)
		out, err := Adopt(data)
		if !bytes.Equal(in, data) {
			t.Fatal("Adopt modified its input")
		}
		if err != nil {
			if !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrNothingToAdopt) {
				t.Fatalf("error %q matches neither ErrInvalid nor ErrNothingToAdopt", err)
			}
			return
		}
		if !oneLineRemoved(data, out) {
			t.Fatalf("output is not the input minus one line:\nin  %q\nout %q", data, out)
		}
		file, err := Parse(out, Private)
		if err != nil {
			t.Fatalf("adopted file does not parse: %v", err)
		}
		if file.Origin != nil || file.Effective != Private {
			t.Fatal("adopted file still has an origin")
		}
		checkFile(t, file, Private)
		if _, err := Adopt(out); !errors.Is(err, ErrNothingToAdopt) {
			t.Fatalf("second adopt: %v", err)
		}
	})
}
