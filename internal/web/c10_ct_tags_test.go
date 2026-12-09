package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// C10 fix round, package ct: machine tags through POST /api/v1/tags.

// c10ctListedTags returns kid's tags as GET /api/v1/tags lists them.
func c10ctListedTags(t *testing.T, e *phaseCEnv, machine string) []string {
	t.Helper()
	rec := e.req(t, http.MethodGet, "/api/v1/tags", authFull, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list tags: %s", c10ctAnswer(t, rec))
	}
	var resp tagsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Tags[machine]
}

// #32: a tag list with repeats is stored without them, and only the
// distinct tags count toward the limit of 8; the audit line names the tags
// as stored.
func TestC10SetTagsDropsRepeats(t *testing.T) {
	e := newPhaseCEnv(t, "offline:kid")
	set := func(tags []string) int {
		t.Helper()
		return e.req(t, http.MethodPost, "/api/v1/tags", authFull, setTagsRequest{Machine: "kid", Tags: tags}).Code
	}
	if code := set([]string{"work", "work"}); code != http.StatusOK {
		t.Fatalf("a repeated tag: %d", code)
	}
	if got := c10ctListedTags(t, e, "kid"); !slices.Equal(got, []string{"work"}) {
		t.Fatalf("listed tags %q, want [work]", got)
	}
	if last := hdlLastEntry(t, e.parent); last.Op != "tags.set" || !slices.Equal(last.Tags, []string{"work"}) {
		t.Fatalf("audit line %+v, want tags.set [work]", last)
	}
	eight := make([]string, hdlMaxMachineTags)
	for i := range eight {
		eight[i] = fmt.Sprintf("t%d", i)
	}
	if code := set(append([]string{"t3", "t3"}, eight...)); code != http.StatusOK {
		t.Fatalf("8 distinct tags with repeats: %d", code)
	}
	if got := c10ctListedTags(t, e, "kid"); !slices.Equal(got, eight) {
		t.Fatalf("listed tags %q, want %q", got, eight)
	}
	if code := set(append(slices.Clone(eight), "t8")); code != http.StatusBadRequest {
		t.Fatalf("9 distinct tags: %d, want 400", code)
	}
}
