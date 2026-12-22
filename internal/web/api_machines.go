package web

import (
	"net/http"
	"sort"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// machineSummary and machineDetail always carry "caps": [] when the
// machine holds no grant, so a client never has to tell a missing field
// from an empty grant set.
type machineSummary struct {
	Name       string                  `json:"name"`
	Role       remote.Role             `json:"role"`
	Caps       []string                `json:"caps"`
	EnrolledAt string                  `json:"enrolledAt"`
	LastSeen   *string                 `json:"lastSeen,omitempty"`
	Online     bool                    `json:"online"`
	System     *remote.InventorySystem `json:"system,omitempty"`
}

type machinesResponse struct {
	Machines []machineSummary `json:"machines"`
}

func (h *apiHandlers) listMachines(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.hub.Status()
	if err != nil {
		h.log.Printf("listMachines: status error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		// Inventory may not exist yet; treat as empty.
		invMap = nil
	}
	out := make([]machineSummary, 0, len(statuses))
	for _, s := range statuses {
		ms := machineSummary{
			Name:       s.Name,
			Role:       s.Role,
			Caps:       hdlCaps(s.Caps),
			EnrolledAt: s.EnrolledAt.UTC().Format("2006-01-02T15:04:05Z"),
			Online:     s.Online,
		}
		if s.LastSeen != nil {
			t := s.LastSeen.UTC().Format("2006-01-02T15:04:05Z")
			ms.LastSeen = &t
		}
		if invMap != nil {
			if inv, ok := invMap[s.Name]; ok {
				sys := inv.System
				ms.System = &sys
			}
		}
		out = append(out, ms)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, http.StatusOK, machinesResponse{Machines: out})
}

type machineDetail struct {
	Name       string                  `json:"name"`
	Role       remote.Role             `json:"role"`
	Caps       []string                `json:"caps"`
	EnrolledAt string                  `json:"enrolledAt"`
	LastSeen   *string                 `json:"lastSeen,omitempty"`
	Online     bool                    `json:"online"`
	Inventory  *remote.InventoryResult `json:"inventory,omitempty"`
}

func (h *apiHandlers) getMachine(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !hdlValidMachine(w, name) {
		return
	}
	statuses, err := h.hub.Status()
	if err != nil {
		h.log.Printf("getMachine: status error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	var found *remote.AgentStatus
	for i := range statuses {
		if statuses[i].Name == name {
			found = &statuses[i]
			break
		}
	}
	if found == nil {
		writeJSONError(w, http.StatusNotFound, "machine not found")
		return
	}
	detail := machineDetail{
		Name:       found.Name,
		Role:       found.Role,
		Caps:       hdlCaps(found.Caps),
		EnrolledAt: found.EnrolledAt.UTC().Format("2006-01-02T15:04:05Z"),
		Online:     found.Online,
	}
	if found.LastSeen != nil {
		t := found.LastSeen.UTC().Format("2006-01-02T15:04:05Z")
		detail.LastSeen = &t
	}
	invMap, err := h.hub.State().LoadInventory()
	if err == nil {
		if inv, ok := invMap[name]; ok {
			inv = redactLockedConfig(inv)
			detail.Inventory = &inv
		}
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *apiHandlers) getMachineInventory(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !hdlValidMachine(w, name) {
		return
	}
	invMap, err := h.hub.State().LoadInventory()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal error")
		return
	}
	inv, ok := invMap[name]
	if !ok {
		writeJSONError(w, http.StatusNotFound, "no inventory collected")
		return
	}
	writeJSON(w, http.StatusOK, redactLockedConfig(inv))
}

// redactLockedConfig returns inv with the remote variable names of every
// profile that holds secret references emptied (count kept): the panel
// shows no names of a locked profile (phase G, G3-14). It is a display rule,
// not a boundary against the hub, which stores the names as sent. inv's
// profiles and blocks are copied, never changed in place.
func redactLockedConfig(inv remote.InventoryResult) remote.InventoryResult {
	if len(inv.Profiles) == 0 {
		return inv
	}
	profiles := make([]remote.InventoryProfile, len(inv.Profiles))
	copy(profiles, inv.Profiles)
	for i := range profiles {
		profiles[i].Config = lockedConfig(profiles[i].Config, profiles[i].HasReferences)
	}
	inv.Profiles = profiles
	return inv
}

// lockedConfig returns c, or for a locked profile a copy of c without its
// remote names (an empty list; the count stays).
func lockedConfig(c *remote.InventoryConfig, locked bool) *remote.InventoryConfig {
	if c == nil || !locked {
		return c
	}
	cp := *c
	cp.RemoteNames = []string{}
	return &cp
}

// hdlCaps returns caps, or an empty list instead of nil.
func hdlCaps(caps []string) []string {
	if caps == nil {
		return []string{}
	}
	return caps
}
