package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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

// Tags returns the stored tags of the enrolled machines, keyed by agent name.
// A missing file is the normal empty state. Tags of a machine that is no
// longer enrolled are left out: revoke removes them, but an older envmgr may
// have left some behind, and they must never put a revoked name (or a new
// machine enrolled under it) into a tag group.
func (h *HubState) Tags() (map[string][]string, error) {
	all, err := h.readTags()
	if err != nil {
		return nil, err
	}
	names, err := h.enrolledNames()
	if err != nil {
		return nil, err
	}
	for machine := range all {
		if !names[machine] {
			delete(all, machine)
		}
	}
	return all, nil
}

// TaggedAgents returns the enrolled machines that carry at least one of
// tags, sorted by name, each with its record as read now. A fan-out acts on
// them one after another and compares each record with the machine's
// current one just before it relays to it, so a machine revoked or enrolled
// again under the same name meanwhile is not written to (CredentialHash
// names the enrollment). agents.json is read before tags.json: enrolling a
// machine drops the tags stored under its name before it writes
// agents.json, so a record read first is never paired with the tags of an
// earlier machine of that name.
func (h *HubState) TaggedAgents(tags []string) ([]AgentRecord, error) {
	agents, err := h.Agents()
	if err != nil {
		return nil, err
	}
	all, err := h.readTags()
	if err != nil {
		return nil, err
	}
	var out []AgentRecord
	for _, a := range agents {
		for _, tag := range all[a.Name] {
			if slices.Contains(tags, tag) {
				out = append(out, a)
				break
			}
		}
	}
	return out, nil
}

// readTags reads tags.json as stored, entries of revoked machines included.
func (h *HubState) readTags() (map[string][]string, error) {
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

// SetTags replaces the tag set of one enrolled machine. The set is stored
// sorted and without repeats; tag names are validated like profile names,
// at most 8 distinct tags per machine. The tags of a machine that is not
// enrolled cannot be set (ErrAgentNotFound). The rewrite keeps only
// enrolled machines, so it also drops entries an older envmgr left for
// revoked ones.
func (h *HubState) SetTags(machine string, tags []string) error {
	tags = slices.Compact(slices.Sorted(slices.Values(tags)))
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
			all[machine] = tags
		}
		return writeJSONFile(filepath.Join(h.dir, tagsFile), all)
	})
}
