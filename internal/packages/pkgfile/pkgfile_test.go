package pkgfile

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

func TestPolicyZeroIsPublic(t *testing.T) {
	var p Policy
	if p != Public || Public == Private {
		t.Fatal("the zero Policy must be Public")
	}
	var f File
	if f.Effective != Public {
		t.Fatal("a zero File must be Public")
	}
	if Public.String() != "public" || Private.String() != "private" || Policy(7).String() != "Policy(7)" {
		t.Fatal("Policy.String")
	}
}

func TestOriginKinds(t *testing.T) {
	var o Origin
	if o.Kind != OriginUnknown {
		t.Fatal("zero Origin must be unknown")
	}
	want := map[OriginKind]string{OriginPath: "path", OriginDotfiles: "dotfiles", OriginHome: "home", OriginHub: "hub", OriginURL: "url", OriginUnknown: ""}
	for k, v := range want {
		if string(k) != v {
			t.Errorf("%q != %q", k, v)
		}
	}
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestHash(t *testing.T) {
	const lf = "version: 1\ngroups:\n  base: [git]\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if Hash([]byte(lf)) != sum(lf) {
		t.Fatal("plain LF file must hash to its own sha256")
	}
	if Hash([]byte(crlf)) != sum(lf) {
		t.Fatal("CRLF must hash like LF")
	}
	if Hash(append([]byte{0xEF, 0xBB, 0xBF}, crlf...)) != sum(lf) {
		t.Fatal("BOM + CRLF must hash like LF")
	}
	if Hash([]byte("a\rb")) != sum("a\rb") {
		t.Fatal("a lone CR is kept")
	}
	if Hash([]byte("a\r\r\nb")) != sum("a\r\nb") {
		t.Fatal("only CRLF pairs become LF")
	}
	if Hash([]byte("x\xEF\xBB\xBF")) != sum("x\xEF\xBB\xBF") {
		t.Fatal("only a leading BOM is removed")
	}
	if Hash([]byte("\xEF\xBB\xBF\xEF\xBB\xBFx")) != sum("\xEF\xBB\xBFx") {
		t.Fatal("only one BOM is removed")
	}
	if Hash(nil) != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal("empty input")
	}
	if Hash([]byte(lf)) == Hash([]byte(lf+" ")) {
		t.Fatal("different content, same hash")
	}
	data := []byte(crlf)
	before := string(data)
	Hash(data)
	if string(data) != before {
		t.Fatal("Hash modified its input")
	}
}

func testFile() *File {
	return &File{Version: 1, Groups: []Group{
		{Name: "base", Items: []Item{{Name: "git", Line: 3}, {Name: "ripgrep", Line: 3}}},
		{Name: "dev", Items: []Item{
			{Name: "go", Line: 6},
			{Name: "docker", OS: []string{"linux", "darwin"}, Line: 7},
			{Name: "git", Line: 8},
		}},
		{Name: "work", Items: []Item{
			{Name: "my-tool", Map: map[pkgid.Manager]Mapping{pkgid.Apt: {ID: "my-tool-pkg"}}, Binaries: []string{"mytool"}, Line: 10},
			{Name: "docker", OS: []string{"darwin", "linux", "linux"}, Line: 11},
		}},
		{Name: "clash", Items: []Item{{Name: "go", Via: pkgid.Brew, Line: 13}}},
	}}
}

func itemNames(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Name
	}
	return out
}

func TestSelect(t *testing.T) {
	f := testFile()
	cases := []struct {
		name          string
		groups, names []string
		want          []string
		err           string
	}{
		{name: "all groups conflict", err: `"go" is defined in group "dev" (line 6) and group "clash" (line 13)`},
		{name: "one group", groups: []string{"base"}, want: []string{"git", "ripgrep"}},
		{name: "two groups dedupe", groups: []string{"dev", "base"}, want: []string{"git", "ripgrep", "go", "docker"}},
		{name: "same options as a set", groups: []string{"dev", "work"}, want: []string{"go", "docker", "git", "my-tool"}},
		{name: "repeated group", groups: []string{"base", "base"}, want: []string{"git", "ripgrep"}},
		{name: "conflict in selected groups", groups: []string{"dev", "clash"}, err: "different options"},
		{name: "no conflict when unselected", groups: []string{"clash"}, want: []string{"go"}},
		{name: "unknown group", groups: []string{"dve"}, err: `unknown group "dve"; the groups are "base", "dev", "work", "clash"`},
		{name: "group case", groups: []string{"Base"}, err: "unknown group"},
		{name: "names from file", names: []string{"my-tool", "ripgrep"}, want: []string{"my-tool", "ripgrep"}},
		{name: "name not in file", names: []string{"bat"}, want: []string{"bat"}},
		{name: "names dedupe", names: []string{"bat", "bat", "git"}, want: []string{"bat", "git"}},
		{name: "name defined twice same", names: []string{"docker"}, want: []string{"docker"}},
		{name: "name defined twice differently", names: []string{"go"}, err: `"go" is defined in group "dev" (line 6) and group "clash" (line 13)`},
		{name: "groups and names", groups: []string{"base"}, names: []string{"bat", "git", "my-tool"}, want: []string{"git", "ripgrep", "bat", "my-tool"}},
		{name: "name conflicts with selected group", groups: []string{"clash"}, names: []string{"go"}, err: "different options"},
		{name: "invalid name", names: []string{"Bad Name"}, err: "invalid package name"},
		{name: "hostile name", names: []string{"a\x1b[31m"}, err: `"a\x1b[31m"`},
		{name: "empty name", names: []string{""}, err: "invalid package name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.Select(tc.groups, tc.names)
			if tc.err != "" {
				if err == nil {
					t.Fatalf("no error, got %q", itemNames(got))
				}
				if !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %q does not contain %q", err, tc.err)
				}
				if strings.ContainsAny(err.Error(), "\x1b\n\r") {
					t.Fatalf("raw control in %q", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(itemNames(got), tc.want) {
				t.Fatalf("got %q, want %q", itemNames(got), tc.want)
			}
		})
	}
}

func TestSelectAll(t *testing.T) {
	f := testFile()
	f.Groups = f.Groups[:3] // without the clash group
	got, err := f.Select(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"git", "ripgrep", "go", "docker", "my-tool"}; !reflect.DeepEqual(itemNames(got), want) {
		t.Fatalf("got %q, want %q", itemNames(got), want)
	}
	// The first definition is kept, with its line.
	if got[3].Line != 7 || got[0].Line != 3 {
		t.Fatalf("lines: %+v", got)
	}
	if got[4].Map[pkgid.Apt].ID != "my-tool-pkg" || got[4].Binaries[0] != "mytool" {
		t.Fatalf("my-tool options lost: %+v", got[4])
	}
	// Twice the same answer.
	again, _ := f.Select(nil, nil)
	if !reflect.DeepEqual(got, again) {
		t.Fatal("not deterministic")
	}
}

func TestSelectBareItem(t *testing.T) {
	got, err := testFile().Select(nil, []string{"bat"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []Item{{Name: "bat"}}) {
		t.Fatalf("bare item: %+v", got)
	}
}

func TestSelectReturnsCopies(t *testing.T) {
	f := testFile()
	got, err := f.Select([]string{"work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got[0].Map[pkgid.Apt] = Mapping{ID: "changed"}
	got[0].Binaries[0] = "changed"
	got[1].OS[0] = "windows"
	w := f.Groups[2].Items
	if w[0].Map[pkgid.Apt].ID != "my-tool-pkg" || w[0].Binaries[0] != "mytool" || w[1].OS[0] != "darwin" {
		t.Fatal("Select result shares memory with the File")
	}
}

func TestSelectNilFile(t *testing.T) {
	var f *File
	got, err := f.Select(nil, []string{"git"})
	if err != nil || !reflect.DeepEqual(itemNames(got), []string{"git"}) {
		t.Fatalf("nil file names: %v %v", got, err)
	}
	if _, err := f.Select([]string{"base"}, nil); err == nil || !strings.Contains(err.Error(), "no package file") {
		t.Fatalf("nil file group: %v", err)
	}
	if got, err := f.Select(nil, nil); err != nil || len(got) != 0 {
		t.Fatalf("nil file, nothing: %v %v", got, err)
	}
}

func TestSameOptions(t *testing.T) {
	base := Item{Name: "x", OS: []string{"linux"}}
	diff := []Item{
		{Name: "x"},                         // os absent
		{Name: "x", OS: []string{}},         // os empty
		{Name: "x", OS: []string{"darwin"}}, // other os
		{Name: "x", OS: []string{"linux", "darwin"}},
		{Name: "x", OS: []string{"linux"}, Arch: []string{"arm64"}},
		{Name: "x", OS: []string{"linux"}, Distro: []string{"ubuntu"}},
		{Name: "x", OS: []string{"linux"}, Via: pkgid.Apt},
		{Name: "x", OS: []string{"linux"}, Binaries: []string{}},
		{Name: "x", OS: []string{"linux"}, Map: map[pkgid.Manager]Mapping{pkgid.Apt: {ID: "y"}}},
		{Name: "y", OS: []string{"linux"}},
	}
	for _, d := range diff {
		if sameOptions(base, d) || sameOptions(d, base) {
			t.Errorf("%+v counted as the same as %+v", d, base)
		}
	}
	if !sameOptions(base, Item{Name: "x", OS: []string{"linux", "linux"}, Line: 99}) {
		t.Error("duplicates and Line must not matter")
	}
	a := Item{Name: "x", Map: map[pkgid.Manager]Mapping{pkgid.Scoop: {ID: "x", Bucket: "main"}}}
	b := Item{Name: "x", Map: map[pkgid.Manager]Mapping{pkgid.Scoop: {ID: "x", Bucket: "extras"}}}
	if sameOptions(a, b) {
		t.Error("buckets differ")
	}
	if sameSet([]string{}, []string{""}) {
		t.Error(`[] and [""] differ`)
	}
}
