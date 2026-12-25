package pkgfile

import (
	"errors"
	"testing"
)

// Select's error for a missing group matches ErrUnknownGroup and keeps its
// text exactly, with and without groups in the file; its other errors do
// not match it.
func TestUnknownGroupMatchesItsSentinel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		f      *File
		groups []string
		want   string
	}{
		{"a file with groups", testFile(), []string{"base", "dve"}, `unknown group "dve"; the groups are "base", "dev", "work", "clash"`},
		{"no file", nil, []string{"dve"}, `unknown group "dve": there is no package file with groups`},
		{"a file without groups", &File{Version: 1}, []string{"dve"}, `unknown group "dve": there is no package file with groups`},
	} {
		_, err := tc.f.Select(tc.groups, nil)
		if !errors.Is(err, ErrUnknownGroup) {
			t.Errorf("%s: %v does not match ErrUnknownGroup", tc.name, err)
		}
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: the text changed: %v", tc.name, err)
		}
	}
	if ErrUnknownGroup.Error() != "unknown group" {
		t.Fatalf("the sentinel's text is %q", ErrUnknownGroup)
	}
	for name, sel := range map[string][2][]string{
		"conflict in selected groups":        {{"dev", "clash"}, nil},
		"every group, with a conflict":       {nil, nil},
		"a name defined twice":               {nil, {"go"}},
		"an invalid package name":            {nil, {"Bad Name"}},
		"a name in conflict with a group":    {{"clash"}, {"go"}},
		"an invalid name before a bad group": {{"dve"}, {"Bad Name"}},
	} {
		_, err := testFile().Select(sel[0], sel[1])
		if err == nil {
			t.Fatalf("%s: control: no error", name)
		}
		if errors.Is(err, ErrUnknownGroup) {
			t.Errorf("%s: %v matches ErrUnknownGroup", name, err)
		}
	}
}
