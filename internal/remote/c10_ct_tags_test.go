package remote

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// C10 fix round, package ct: machine tags.

// c10ctEnroll enrolls a read-write machine name in st and returns its record.
func c10ctEnroll(t *testing.T, st *HubState, name string) AgentRecord {
	t.Helper()
	inv, _, err := st.CreateInvite(name, RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rec, _, err := st.Enroll(inv, "")
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// c10ctTagsOf returns the stored tags of machine.
func c10ctTagsOf(t *testing.T, st *HubState, machine string) []string {
	t.Helper()
	all, err := st.Tags()
	if err != nil {
		t.Fatal(err)
	}
	return all[machine]
}

// #32: SetTags stores a machine's tags sorted and without repeats, and
// counts the distinct tags toward the limit of 8.
func TestC10SetTagsDropsRepeats(t *testing.T) {
	st := NewHubState(t.TempDir())
	c10ctEnroll(t, st, "m1")
	if err := st.SetTags("m1", []string{"work", "linux", "work"}); err != nil {
		t.Fatal(err)
	}
	if got := c10ctTagsOf(t, st, "m1"); !slices.Equal(got, []string{"linux", "work"}) {
		t.Fatalf("stored tags %q, want [linux work]", got)
	}
	eight := make([]string, 8)
	for i := range eight {
		eight[i] = fmt.Sprintf("t%d", i)
	}
	if err := st.SetTags("m1", append(slices.Clone(eight), "t0", "t7")); err != nil {
		t.Fatalf("8 distinct tags with repeats: %v", err)
	}
	if got := c10ctTagsOf(t, st, "m1"); !slices.Equal(got, eight) {
		t.Fatalf("stored tags %q, want %q", got, eight)
	}
	if err := st.SetTags("m1", append(slices.Clone(eight), "t8")); err == nil {
		t.Fatal("9 distinct tags were accepted")
	}
	if got := c10ctTagsOf(t, st, "m1"); !slices.Equal(got, eight) {
		t.Fatalf("a refused set changed the tags to %q", got)
	}
}

// #30: TaggedAgents resolves tags to the enrolled machines carrying any of
// them, sorted by name, with each machine's record as stored (its
// CredentialHash names the enrollment a fan-out checks again before each
// relay). Entries left in tags.json for a machine no longer enrolled are
// ignored, and a machine enrolled again under a name has none of the old
// tags (D18).
func TestC10TaggedAgents(t *testing.T) {
	st := NewHubState(t.TempDir())
	for _, m := range []string{"m3", "m1", "m2"} {
		c10ctEnroll(t, st, m)
	}
	for m, tags := range map[string][]string{"m1": {"a"}, "m2": {"b"}, "m3": {"a", "b"}} {
		if err := st.SetTags(m, tags); err != nil {
			t.Fatal(err)
		}
	}
	names := func(tags ...string) []string {
		t.Helper()
		got, err := st.TaggedAgents(tags)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range got {
			cur, err := st.Agent(a.Name)
			if err != nil {
				t.Fatal(err)
			}
			if a.CredentialHash == "" || a.CredentialHash != cur.CredentialHash {
				t.Fatalf("%s: the record is not the stored enrollment", a.Name)
			}
			out = append(out, a.Name)
		}
		return out
	}
	for _, c := range []struct {
		tags []string
		want []string
	}{
		{[]string{"a"}, []string{"m1", "m3"}},
		{[]string{"b", "a"}, []string{"m1", "m2", "m3"}},
		{[]string{"c"}, nil},
	} {
		if got := names(c.tags...); !slices.Equal(got, c.want) {
			t.Fatalf("TaggedAgents(%q) = %q, want %q", c.tags, got, c.want)
		}
	}
	if err := st.Revoke("m1"); err != nil {
		t.Fatal(err)
	}
	// What an older envmgr could leave behind: tags of a revoked machine.
	stale := `{"m1":["a"],"m3":["a","b"]}`
	if err := os.WriteFile(filepath.Join(st.dir, tagsFile), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := names("a"); !slices.Equal(got, []string{"m3"}) {
		t.Fatalf("after m1's revocation: %q, want [m3]", got)
	}
	c10ctEnroll(t, st, "m1")
	if got := names("a"); !slices.Equal(got, []string{"m3"}) {
		t.Fatalf("after m1 enrolled again: %q, want [m3]", got)
	}
}
