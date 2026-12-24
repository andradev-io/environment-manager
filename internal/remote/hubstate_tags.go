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

// templatesFile holds the panel's profile templates. Its format belongs to
// internal/web, which reads and changes it only through ReadTemplatesFile
// and UpdateTemplatesFile; the CLI never touches it. It lives here, next to
// the tags, as the other panel-side hub state.
const templatesFile = "templates.json"

// ReadTemplatesFile returns the content of templates.json, nil when there is
// none. It is read like the other state files (readStateFile), through the
// moment a replace makes it unreadable on Windows.
func (h *HubState) ReadTemplatesFile() ([]byte, error) { return h.readPanelFile(templatesFile) }

// UpdateTemplatesFile changes templates.json under the hub state lock, like
// the other state files. Only the panel writes it, but two hubs can serve the
// panel from one home for a while (two `parent serve` started together both
// pass the "a hub is already running" probe, and a stopping hub still drains
// its panel after it removed admin.json); without the lock, two
// read-change-write cycles could each drop the other's change. update gets
// the current content (nil when there is none) and returns the new content,
// or nil to leave the file as it is; when it fails nothing is written and its
// error is returned. The new content is written like the other state files:
// a 0600 temp file renamed over the old one, the rename retried for a moment
// while Windows refuses to replace a file another process has open.
func (h *HubState) UpdateTemplatesFile(update func(old []byte) ([]byte, error)) error {
	return h.updatePanelFile(templatesFile, update)
}

// configServersFile holds the config servers saved in the panel (names and
// URLs). Its format belongs to internal/web, like that of templates.json. It
// is not the CLI's config-servers.json, which is one folder up.
const configServersFile = "config-servers.json"

// ReadConfigServersFile returns the content of the panel's
// config-servers.json, nil when there is none (see ReadTemplatesFile).
func (h *HubState) ReadConfigServersFile() ([]byte, error) {
	return h.readPanelFile(configServersFile)
}

// UpdateConfigServersFile changes the panel's config-servers.json under the
// hub state lock (see UpdateTemplatesFile).
func (h *HubState) UpdateConfigServersFile(update func(old []byte) ([]byte, error)) error {
	return h.updatePanelFile(configServersFile, update)
}

// readPanelFile reads one of the panel's state files, nil when there is none.
func (h *HubState) readPanelFile(name string) ([]byte, error) {
	b, err := readStateFile(filepath.Join(h.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// updatePanelFile replaces one of the panel's state files with what update
// makes of it, under the hub state lock.
func (h *HubState) updatePanelFile(name string, update func(old []byte) ([]byte, error)) error {
	return h.withLock(func() error {
		old, err := h.readPanelFile(name)
		if err != nil {
			return err
		}
		next, err := update(old)
		if err != nil || next == nil {
			return err
		}
		return writeFileAtomic(filepath.Join(h.dir, name), next)
	})
}
