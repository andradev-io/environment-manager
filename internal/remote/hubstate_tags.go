package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// tagsFile stores panel-side machine tags: {"laptop":["work","linux"], ...}.
// Tags are metadata the hub keeps about its children; the child never sees
// them. A separate file (not agents.json) keeps ownership clear: agents.json
// is written by both the CLI and the hub and a tag write must not race an
// enrollment.
const tagsFile = "tags.json"

// maxTagsPerMachine bounds the tag set of one machine.
const maxTagsPerMachine = 8

// Tags returns the stored tags keyed by agent name. A missing file is the
// normal empty state.
func (h *HubState) Tags() (map[string][]string, error) {
	b, err := readStateFile(filepath.Join(h.dir, tagsFile))
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string][]string
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", tagsFile, err)
	}
	if m == nil {
		m = map[string][]string{}
	}
	return m, nil
}

// SetTags replaces the tag set of one enrolled machine. Tag names are
// validated like profile names, at most 8 per machine.
func (h *HubState) SetTags(machine string, tags []string) error {
	if len(tags) > maxTagsPerMachine {
		return fmt.Errorf("at most %d tags per machine", maxTagsPerMachine)
	}
	for _, tag := range tags {
		if !profile.ValidName(tag) {
			return fmt.Errorf("invalid tag name %q", tag)
		}
	}
	return h.withLock(func() error {
		if _, err := h.Agent(machine); err != nil {
			return err
		}
		all, err := h.Tags()
		if err != nil {
			return err
		}
		if len(tags) == 0 {
			delete(all, machine)
		} else {
			sorted := append([]string(nil), tags...)
			sort.Strings(sorted)
			all[machine] = sorted
		}
		return writeJSONFile(filepath.Join(h.dir, tagsFile), all)
	})
}
