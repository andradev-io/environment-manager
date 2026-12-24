package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/remote"
)

// Config servers saved in the panel: a name for a server URL, offered by the
// attach dialog. They live on the parent only, in
// <parentDir>/config-servers.json, apart from the CLI's own list
// (`envmgr config server`), whose current server decides where this user's
// commands go. A saved server is a shortcut: nothing is fetched when one is
// saved, no API key is involved, no machine hears of it, and an attach still
// sends the URL and asks for a TOTP code. Writes are session-only.

// registerConfigServersRest registers the routes of the saved servers.
func registerConfigServersRest(api routeRegistrar, h *apiHandlers) {
	api.HandleFunc("GET /api/v1/config-servers", h.listConfigServers)
	api.HandleFunc("PUT /api/v1/config-servers/{name}", h.putConfigServer)
	api.HandleFunc("DELETE /api/v1/config-servers/{name}", h.deleteConfigServer)
}

// maxSavedServers bounds the list.
const maxSavedServers = 50

const (
	savedServerTextName = "invalid server name (1-64 letters, digits, '_' or '-', starting with a letter or digit)"
	savedServerTextURL  = "url is required"
)

var (
	errSavedServerExists   = errors.New("config server already exists")
	errSavedServerNotFound = errors.New("config server not found")
	errSavedServersFull    = fmt.Errorf("at most %d config servers can be saved", maxSavedServers)
)

// savedServer is one entry of config-servers.json.
type savedServer struct {
	URL string `json:"url"`
}

// savedServers is the content of config-servers.json.
type savedServers struct {
	Default string                 `json:"default,omitempty"`
	Servers map[string]savedServer `json:"servers"`
}

// parseSavedServers decodes the file (nil: an empty list). It can be edited
// by hand, so every entry is checked like new input.
func parseSavedServers(b []byte) (savedServers, error) {
	var s savedServers
	if b != nil {
		if err := json.Unmarshal(b, &s); err != nil {
			return s, err
		}
	}
	if s.Servers == nil {
		s.Servers = map[string]savedServer{}
	}
	for name, e := range s.Servers {
		if !configsrc.ValidServerName(name) || attachServerError(e.URL) != "" {
			return s, fmt.Errorf("invalid entry %q", name)
		}
	}
	if _, ok := s.Servers[s.Default]; !ok {
		s.Default = ""
	}
	return s, nil
}

// updateSavedServers runs change on the stored list under the hub state lock
// and stores the result. An error from change is returned and nothing is
// written.
func updateSavedServers(dir string, change func(s *savedServers) error) error {
	return remote.NewHubState(dir).UpdateConfigServersFile(func(old []byte) ([]byte, error) {
		s, err := parseSavedServers(old)
		if err != nil {
			return nil, err
		}
		if err := change(&s); err != nil {
			return nil, err
		}
		return json.MarshalIndent(s, "", "  ")
	})
}

type configServerView struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Default bool   `json:"default"`
}

type configServersResponse struct {
	Servers []configServerView `json:"servers"`
}

// listConfigServers handles GET /api/v1/config-servers, sorted by name.
func (h *apiHandlers) listConfigServers(w http.ResponseWriter, r *http.Request) {
	b, err := remote.NewHubState(h.parentDir).ReadConfigServersFile()
	var s savedServers
	if err == nil {
		s, err = parseSavedServers(b)
	}
	if err != nil {
		h.log.Printf("config servers read: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]configServerView, 0, len(s.Servers))
	for name, e := range s.Servers {
		out = append(out, configServerView{Name: name, URL: e.URL, Default: name == s.Default})
	}
	slices.SortFunc(out, func(a, b configServerView) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, configServersResponse{Servers: out})
}

// putConfigServerRequest is the body of PUT /api/v1/config-servers/{name}.
// Default true makes the server the default, false clears it when it was,
// and left out keeps it.
type putConfigServerRequest struct {
	URL     string `json:"url"`
	Default *bool  `json:"default"`
}

// putConfigServer handles PUT /api/v1/config-servers/{name}[?create=1]:
// creates or replaces a saved server; with ?create=1 an existing one is
// refused with 409. The URL follows the attach rule, checked as sent, so a
// saved server can always be attached. A request refused for its input is
// not audited.
func (h *apiHandlers) putConfigServer(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name, ok := savedServerName(w, r)
	if !ok {
		return
	}
	var req putConfigServerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	text := attachServerError(req.URL)
	if req.URL == "" {
		text = savedServerTextURL
	}
	if text != "" {
		writeJSONError(w, http.StatusBadRequest, text)
		return
	}
	create := r.URL.Query().Get("create") == "1"
	ae := &auditEntry{Op: "config-servers.put", Target: name, Server: req.URL}
	if create {
		ae.Op = "config-servers.create"
	}
	err := updateSavedServers(h.parentDir, func(s *savedServers) error {
		_, exists := s.Servers[name]
		if exists && create {
			return errSavedServerExists
		}
		if !exists && len(s.Servers) >= maxSavedServers {
			return errSavedServersFull
		}
		s.Servers[name] = savedServer{URL: req.URL}
		switch {
		case req.Default == nil:
		case *req.Default:
			s.Default = name
		case s.Default == name:
			s.Default = ""
		}
		return nil
	})
	h.answerSavedServerWrite(w, r, ae, err)
}

// deleteConfigServer handles DELETE /api/v1/config-servers/{name}. Profiles
// already attached keep their server.
func (h *apiHandlers) deleteConfigServer(w http.ResponseWriter, r *http.Request) {
	if !hdlSessionOnly(w, r) {
		return
	}
	name, ok := savedServerName(w, r)
	if !ok {
		return
	}
	ae := &auditEntry{Op: "config-servers.delete", Target: name}
	err := updateSavedServers(h.parentDir, func(s *savedServers) error {
		e, exists := s.Servers[name]
		if !exists {
			return errSavedServerNotFound
		}
		ae.Server = e.URL
		delete(s.Servers, name)
		if s.Default == name {
			s.Default = ""
		}
		return nil
	})
	h.answerSavedServerWrite(w, r, ae, err)
}

func savedServerName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if !configsrc.ValidServerName(name) {
		writeJSONError(w, http.StatusBadRequest, savedServerTextName)
		return "", false
	}
	return name, true
}

// answerSavedServerWrite audits and answers a write that reached the list.
func (h *apiHandlers) answerSavedServerWrite(w http.ResponseWriter, r *http.Request, ae *auditEntry, err error) {
	if err == nil {
		h.hdlAuditResult(r, ae, true, "")
		writeJSON(w, http.StatusOK, writeResponse{OK: true})
		return
	}
	status, text := http.StatusInternalServerError, "internal error"
	switch {
	case errors.Is(err, errSavedServerExists):
		status, text = http.StatusConflict, err.Error()
	case errors.Is(err, errSavedServerNotFound):
		status, text = http.StatusNotFound, err.Error()
	case errors.Is(err, errSavedServersFull):
		status, text = http.StatusBadRequest, err.Error()
	default:
		h.log.Printf("config servers write %q: %v", ae.Target, err)
	}
	h.hdlAuditResult(r, ae, false, text)
	writeJSONError(w, status, text)
}
