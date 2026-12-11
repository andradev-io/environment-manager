package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Profile templates (phase C6): stored on the parent at
// <parentDir>/templates.json {name: {"vars": {...}}} 0600, atomic writes.
// Values live only on the parent disk; the API never echoes them back (GET
// returns variable NAMES only, PUT answers ok-only). templates.json is
// written only by the panel (the CLI never touches it), but two hubs can
// serve the panel from one home for a while, so it is changed under the hub
// state lock and replaced like the other hub state files
// (remote.HubState.UpdateTemplatesFile). Creating, changing and deleting a
// template is session-only (D11); pushing one stays open to profiles:write
// tokens.

type templateEntry struct {
	Vars map[string]string `json:"vars"`
}

// templateStore reads and writes templates.json in the hub directory of st.
type templateStore struct {
	st *remote.HubState
}

// hdlParseTemplates decodes templates.json's content (nil when there is
// none). The values are included; callers strip them before answering.
func hdlParseTemplates(b []byte) (map[string]templateEntry, error) {
	if b == nil {
		return map[string]templateEntry{}, nil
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
	b, err := t.st.ReadTemplatesFile()
	if err != nil {
		return nil, err
	}
	return hdlParseTemplates(b)
}

// update runs change on the stored templates under the hub state lock and,
// when change reports that it changed them, stores the result. An error
// from change is returned and nothing is written.
func (t *templateStore) update(change func(m map[string]templateEntry) (bool, error)) error {
	return t.st.UpdateTemplatesFile(func(old []byte) ([]byte, error) {
		m, err := hdlParseTemplates(old)
		if err != nil {
			return nil, err
		}
		changed, err := change(m)
		if err != nil || !changed {
			return nil, err
		}
		return json.MarshalIndent(m, "", "  ")
	})
}

// Errors of hdlPut; their text is safe to answer with (names only).
var (
	errHdlTemplateExists        = errors.New("template already exists")
	errHdlTemplateNotFound      = errors.New("template not found (a null value keeps a stored value, so it needs an existing template)")
	errHdlTemplateNoStoredValue = errors.New("no stored value to keep")
)

// hdlVarRefusedError is a variable of the template a save would store that
// remote.CheckVarWrite refuses: a value kept with null from a template
// stored before saves checked their variables. Its text is CheckVarWrite's,
// which names the variable, never the value.
type hdlVarRefusedError struct{ err error }

func (e *hdlVarRefusedError) Error() string { return e.err.Error() }

// hdlCheckVars applies remote.CheckVarWrite to every variable a template
// save would store or a push would write, in name order so that a refusal
// always names the same variable.
func hdlCheckVars(vars map[string]string) error {
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		if err := remote.CheckVarWrite(k, vars[k]); err != nil {
			return err
		}
	}
	return nil
}

// hdlPut stores template name with the given variables, read and written
// under the hub state lock so a concurrent write cannot slip between the
// read and the write. A nil value keeps the value stored for that variable
// (the panel never sees template values, so it sends null for the ones it
// leaves alone); a variable left out of vars is removed. With create, an
// existing template is refused (errHdlTemplateExists); without it the
// template is created or replaced. A nil value needs an existing template
// (errHdlTemplateNotFound) holding that variable
// (errHdlTemplateNoStoredValue). Every variable to be stored must pass
// remote.CheckVarWrite (*hdlVarRefusedError otherwise).
func (t *templateStore) hdlPut(name string, vars map[string]*string, create bool) error {
	return t.update(func(m map[string]templateEntry) (bool, error) {
		cur, exists := m[name]
		if create && exists {
			return false, errHdlTemplateExists
		}
		keys := make([]string, 0, len(vars))
		for k := range vars {
			keys = append(keys, k)
		}
		sort.Strings(keys) // a deterministic error names the first missing variable
		next := make(map[string]string, len(vars))
		for _, k := range keys {
			if v := vars[k]; v != nil {
				next[k] = *v
				continue
			}
			if !exists {
				return false, errHdlTemplateNotFound
			}
			old, ok := cur.Vars[k]
			if !ok {
				return false, fmt.Errorf("variable %s has %w", k, errHdlTemplateNoStoredValue)
			}
			next[k] = old
		}
		if err := hdlCheckVars(next); err != nil {
			return false, &hdlVarRefusedError{err: err}
		}
		m[name] = templateEntry{Vars: next}
		return true, nil
	})
}

// delete removes one template; ok is false when it does not exist.
func (t *templateStore) delete(name string) (ok bool, err error) {
	err = t.update(func(m map[string]templateEntry) (bool, error) {
		if _, ok = m[name]; ok {
			delete(m, name)
		}
		return ok, nil
	})
	return ok, err
}

// templatesFor returns the template store of a parent (hub) directory. Its
// writes are serialized by the hub state lock of that directory, which also
// holds between processes, so a store needs no state of its own.
func templatesFor(dir string) *templateStore {
	return &templateStore{st: remote.NewHubState(dir)}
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

// putTemplateRequest is the body of PUT /api/v1/templates/{name} for a
// client that sends every value. The handler reads the same JSON through
// hdlTemplateBody, where a variable may also be null to keep its stored
// value.
type putTemplateRequest struct {
	Vars map[string]string `json:"vars"`
}

// hdlTemplateBody is putTemplateRequest with nullable values.
type hdlTemplateBody struct {
	Vars map[string]*string `json:"vars"`
}

// putTemplate handles PUT /api/v1/templates/{name}[?create=1] {vars}:
// {"vars": {"NAME": "value" | null}}. The variables sent become the
// template's variables; null keeps the stored value (400 when the template
// or that variable does not exist); with ?create=1 an existing template is
// refused with 409. A variable no parent may write (remote.CheckVarWrite:
// the ENVMGR_ namespace, a NUL byte in the value) is refused with 400 and
// its text, which names the variable: before the store is read when it is
// in the request (not audited), after it when it is a stored value kept
// with null (audited). The response is ok-only; values are never echoed
// back, logged or audited.
func (h *apiHandlers) putTemplate(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name := r.PathValue("name")
	if !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid template name")
		return
	}
	var req hdlTemplateBody
	if !decodeJSON(w, r, &req) {
		return
	}
	for k := range req.Vars {
		if !profile.ValidVar(k) {
			writeJSONError(w, http.StatusBadRequest, "invalid variable name")
			return
		}
	}
	for _, k := range slices.Sorted(maps.Keys(req.Vars)) {
		value := "" // a value kept with null is checked once it is read
		if v := req.Vars[k]; v != nil {
			value = *v
		}
		if err := remote.CheckVarWrite(k, value); err != nil {
			writeJSONError(w, http.StatusBadRequest, hdlAnswerText(err.Error()))
			return
		}
	}
	create := r.URL.Query().Get("create") == "1"
	ae := &auditEntry{Op: "templates.put", Target: name}
	if create {
		ae.Op = "templates.create"
	}
	err := templatesFor(h.parentDir).hdlPut(name, req.Vars, create)
	var refused *hdlVarRefusedError
	switch {
	case err == nil:
		h.hdlAuditResult(r, ae, true, "")
		writeJSON(w, http.StatusOK, writeResponse{OK: true})
	case errors.Is(err, errHdlTemplateExists):
		h.hdlAuditResult(r, ae, false, err.Error())
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errHdlTemplateNotFound), errors.Is(err, errHdlTemplateNoStoredValue), errors.As(err, &refused):
		h.hdlAuditResult(r, ae, false, err.Error())
		writeJSONError(w, http.StatusBadRequest, hdlAuditText(err.Error()))
	default:
		h.log.Printf("template put %q: %v", name, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
	}
}

// deleteTemplate handles DELETE /api/v1/templates/{name}. Session-only (D11).
func (h *apiHandlers) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name := r.PathValue("name")
	if !profile.ValidName(name) {
		writeJSONError(w, http.StatusBadRequest, "invalid template name")
		return
	}
	ae := &auditEntry{Op: "templates.delete", Target: name}
	removed, err := templatesFor(h.parentDir).delete(name)
	if err != nil {
		h.log.Printf("template delete %q: %v", name, err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !removed {
		h.hdlAuditResult(r, ae, false, "template not found")
		writeJSONError(w, http.StatusNotFound, "template not found")
		return
	}
	h.hdlAuditResult(r, ae, true, "")
	writeJSON(w, http.StatusOK, writeResponse{OK: true})
}

// fanoutPushRequest is the body of POST /api/v1/fanout/push-template; like
// every fan-out route it refuses the fields of the other fan-out ops.
type fanoutPushRequest struct {
	Tags     []string `json:"tags"`
	Template string   `json:"template"`
}

// hdlTemplateEmpty refuses the push of a template without variables. Saving
// one stays allowed (the panel creates a template from its name alone, and
// an edit may remove every row); pushing it is refused, which also covers
// the empty templates stored before this check.
const hdlTemplateEmpty = "template has no variables"

// fanoutPushTemplate handles POST /api/v1/fanout/push-template {tags,
// template}: pushes the stored vars through the fan-out runner as one put
// per machine (profile name = template name). Values go to the children
// only; the response and the audit log never carry them. The tags are
// checked before the template is looked up, as the fan-out runner checks
// them, so a request refused for its input writes no audit line. An unknown
// template (404), templates that cannot be read (500), a template without
// variables (400 hdlTemplateEmpty) and a stored variable no parent may
// write (400 with remote.CheckVarWrite's text, which names the variable;
// stored before saves checked it, and every child would refuse it) are
// attempts that failed: one "error" line without a machine, naming the
// template and the tags.
func (h *apiHandlers) fanoutPushTemplate(w http.ResponseWriter, r *http.Request) {
	var req fanoutPushRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !profile.ValidName(req.Template) {
		writeJSONError(w, http.StatusBadRequest, "invalid or missing template name")
		return
	}
	if !hdlFanoutTagsValid(w, req.Tags) {
		return
	}
	ae := &auditEntry{Op: "fanout.put", Profile: req.Template, Tags: req.Tags}
	m, err := templatesFor(h.parentDir).list()
	if err != nil {
		h.log.Printf("push-template: %v", err)
		h.hdlAuditResult(r, ae, false, "internal error")
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	entry, ok := m[req.Template]
	if !ok {
		h.hdlAuditResult(r, ae, false, "template not found")
		writeJSONError(w, http.StatusNotFound, "template not found")
		return
	}
	if len(entry.Vars) == 0 {
		// Its one put per machine would replace the profile of that name
		// with one that has no variables on every tagged machine.
		h.hdlAuditResult(r, ae, false, hdlTemplateEmpty)
		writeJSONError(w, http.StatusBadRequest, hdlTemplateEmpty)
		return
	}
	if err := hdlCheckVars(entry.Vars); err != nil {
		h.hdlAuditResult(r, ae, false, err.Error())
		writeJSONError(w, http.StatusBadRequest, hdlAuditText(err.Error()))
		return
	}
	vars := entry.Vars
	h.runFanout(w, r, req.Tags, req.Template, "fanout.put", "", func(string) remote.Job {
		return remote.Job{Op: remote.OpPut, Args: remote.JobArgs{Profile: req.Template, Vars: vars}}
	})
}
