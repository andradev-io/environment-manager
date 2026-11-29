package pkgfile

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestCheckPublishable(t *testing.T) {
	if err := CheckPublishable([]byte(pub)); err != nil {
		t.Fatalf("clean file: %v", err)
	}
	if err := CheckPublishable([]byte("version: 1\ndescription: work\nprefer: {linux: [native]}\ngroups:\n  base:\n    - git\n    - docker: {os: [linux], via: apt}\n")); err != nil {
		t.Fatalf("filters and via: %v", err)
	}

	cases := []struct {
		name string
		src  string
		want []string // every one must appear
		n    int      // number of reasons
	}{
		{"origin", "version: 1\norigin: {ref: \"hub:a/b\"}\ngroups: {g: [a]}\n", []string{"line 2", "must not have an origin key"}, 1},
		{"comment", "version: 1 # one\ngroups: {g: [a]}\n# two\n", []string{"lines 1, 3"}, 1},
		{"origin and comment", "# mine\nversion: 1\norigin: {ref: \"hub:a/b\"}\ngroups: {g: [a]}\n", []string{"origin key", "comments", "line 1"}, 2},
		{"mapping", "version: 1\ngroups:\n  g:\n    - a: {apt: a1}\n", []string{"not allowed"}, 1},
		{"mapping origin comment", "version: 1\norigin: {ref: \"x\"} # c\ngroups:\n  g:\n    - a: {binaries: [a]}\n", []string{"envmgr packages adopt", "origin key", "comments"}, 3},
		{"invalid yaml", "version: 1\ngroups: [\n", []string{"invalid YAML"}, 1},
		{"comment in empty flow", "version: 1\ngroups: {g: [ # c\n ]}\n", []string{"comments"}, 1},
		{"too large", pub + "# " + strings.Repeat("x", MaxBytesPublic) + "\n", []string{"at most 65536 bytes", "comments"}, 2},
		{"far too large", pub + "# " + strings.Repeat("x", MaxBytes) + "\n", []string{"at most 65536 bytes"}, 1},
		{"releases", "version: 1\nreleases: {}\ngroups: {g: [a]}\n", []string{"reserved for pinned releases"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPublishable([]byte(tc.src))
			var pe *PublishError
			if !errors.As(err, &pe) {
				t.Fatalf("got %v", err)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatal("does not match ErrInvalid")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("%q does not contain %q", err, w)
				}
			}
			if len(pe.Reasons) != tc.n {
				t.Fatalf("%d reasons, want %d: %v", len(pe.Reasons), tc.n, err)
			}
		})
	}
}

func TestCheckPublishableLimits(t *testing.T) {
	build := func(groups, perGroup int) string {
		var b strings.Builder
		b.WriteString("version: 1\ngroups:\n")
		for i := 0; i < groups; i++ {
			fmt.Fprintf(&b, "  g%d: [", i)
			for j := 0; j < perGroup; j++ {
				if j > 0 {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "p%d", j)
			}
			b.WriteString("]\n")
		}
		return b.String()
	}
	if err := CheckPublishable([]byte(build(50, 10))); err != nil {
		t.Fatalf("50 groups, 500 items: %v", err)
	}
	err := CheckPublishable([]byte(build(51, 10)))
	if err == nil || !strings.Contains(err.Error(), "51 groups") || !strings.Contains(err.Error(), "510 items") {
		t.Fatalf("51 groups: %v", err)
	}
	err = CheckPublishable([]byte(build(10, 51)))
	if err == nil || strings.Contains(err.Error(), "groups;") || !strings.Contains(err.Error(), "510 items") {
		t.Fatalf("510 items: %v", err)
	}
	// Over the file limits too: both reasons, and the parse error.
	err = CheckPublishable([]byte(build(101, 1)))
	var pe *PublishError
	if !errors.As(err, &pe) || len(pe.Reasons) != 2 || !strings.Contains(err.Error(), "101 groups; the limit is 100") {
		t.Fatalf("101 groups: %v", err)
	}
}

func TestCheckPublishableManyComments(t *testing.T) {
	src := pub + strings.Repeat("# c\n", 15)
	err := CheckPublishable([]byte(src))
	if err == nil || !strings.Contains(err.Error(), "and 5 more") {
		t.Fatalf("many comments: %v", err)
	}
}
