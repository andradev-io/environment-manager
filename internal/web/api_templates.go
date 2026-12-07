package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Profile templates (phase C6): stored on the parent at
// <parentDir>/templates.json {name: {"vars": {...}}} 0600, atomic writes.
// Values live only on the parent disk; the API never echoes them back (GET
// returns variable NAMES only, PUT answers ok-only). The store lives here as
// a small templateStore: templates.json is written only by the panel (the
// CLI never touches it), so a process mutex plus atomic replace is enough;
// it does not need the hub state lock, which guards files the CLI also
// writes.

const templatesFile = "templates.json"

type templateEntry struct {
	Vars map[string]string `json:"vars"`
}

// templateStore reads and writes templates.json. One per parent directory.
type templateStore struct {
	dir string
	mu  sync.Mutex
}

func newTemplateStore(dir string) *templateStore { return &templateStore{dir: dir} }

func (t *templateStore) path() string { return filepath.Join(t.dir, templatesFile) }

// listLocked returns the stored templates (values included; callers strip
// them before answering). Callers hold t.mu.
func (t *templateStore) listLocked() (map[string]templateEntry, error) {
	b, err := os.ReadFile(t.path())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]templateEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]templateEntry
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]templateEntry{}
	}
	return m, nil
}

// list returns the stored templates.
func (t *templateStore) list() (map[string]templateEntry, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.listLocked()
}

// put replaces one template (create or overwrite) atomically.
func (t *templateStore) put(name string, entry templateEntry) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, err := t.listLocked()
	if err != nil {
		return err
	}
	m[name] = entry
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(t.path(), b)
}

// delete removes one template; ok is false when it does not exist.
func (t *templateStore) delete(name string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, err := t.listLocked()
	if err != nil {
		return false, err
	}
	if _, ok := m[name]; !ok {
		return false, nil
	}
	delete(m, name)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(t.path(), b)
}

// templatesFor returns the shared store for a parent directory.
var (
	templateMu     sync.Mutex
	templateStores = map[string]*templateStore{}
)

func templatesFor(dir string) *templateStore {
	templateMu.Lock()
	defer templateMu.Unlock()
	t, ok := templateStores[dir]
	if !ok {
		t = newTemplateStore(dir)
		templateStores[dir] = t
	}
	return t
}

// writeFileAtomic writes data to path atomically: a 0600 temp file in the
// same directory, renamed over the target.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// listTemplates handles GET /api/v1/templates: names + variable NAMES only
// (never values).
type templateSummary struct {
	Name     string   `json:"name"`
	VarNames []string `json:"varNames"`
}

type templatesResponse struct {
	Templates []templateSummary `json:"templates"`
}

func (h *apiHandlers) listTemplates(w http.ResponseWriter, r *http.Request) {
	m, err := templatesFor(h.parentDir).list()
	if err != nil {
		h.log.Printf("templates read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]templateSummary, 0, len(m))
	for name, entry := range m {
		names := make([]string, 0, len(entry.Vars))
		for k := range entry.Vars {
			names = append(names, k)
		}
		sort.Strings(names)
		out = append(out, templateSummary{Name: name, VarNames: names})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, templatesResponse{Templates: out})
}

type putTemplateRequest struct {
	Vars map[string]string `json:"vars"`
}

// putTemplate handles PUT /api/v1/templates/{name} {vars}. The response is
// ok-only; the values are never echoed back.
func (h *apiHandlers) putTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid template name")
		return
	}
	var req putTemplateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Vars == nil {
		req.Vars = map[string]string{}
	}
	for k := range req.Vars {
		if !profile.ValidVar(k) {
			writeJSONError(w, http.StatusBadRequest, "invalid variable name")
			return
		}
	}
	if err := templatesFor(h.parentDir).put(name, templateEntry{Vars: req.Vars}); err != nil {
		h.log.Printf("template put: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

// deleteTemplate handles DELETE /api/v1/templates/{name}.
func (h *apiHandlers) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" || !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid template name")
		return
	}
	removed, err := templatesFor(h.parentDir).delete(name)
	if err != nil {
		h.log.Printf("template delete: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !removed {
		writeJSONError(w, http.StatusNotFound, "template not found")
		return
	}
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

// fanoutPushTemplate handles POST /api/v1/fanout/push-template {tags,
// template}: pushes the stored vars through the fan-out runner as one put
// per machine (profile name = template name). Values go to the children
// only; the response and the audit log never carry them.
func (h *apiHandlers) fanoutPushTemplate(w http.ResponseWriter, r *http.Request) {
	var req fanoutRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Template == "" || !profile.ValidName(req.Template) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing template name")
		return
	}
	m, err := templatesFor(h.parentDir).list()
	if err != nil {
		h.log.Printf("push-template: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	entry, ok := m[req.Template]
	if !ok {
		writeJSONError(w, http.StatusNotFound, "template not found")
		return
	}
	vars := entry.Vars
	req.Profile = req.Template
	h.runFanout(w, req, "fanout.put", "", func(machine string) remote.Job {
		return remote.Job{Op: remote.OpPut, Args: remote.JobArgs{Profile: req.Template, Vars: vars}}
	})
}
