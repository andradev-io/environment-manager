package remote

import (
	"fmt"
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
