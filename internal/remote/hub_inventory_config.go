package remote

import (
	"slices"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// The hub's check of the config blocks of an inventory (phase G, section
// 4.8). The child is untrusted: a block that fails any rule is dropped and
// its profile marked ConfigInvalid, so the hub stores and serves either a
// block it accepted or none at all. The upload is never refused for a bad
// block: a 400 would make a G agent drop its blocks as if the hub were older.

const (
	// maxInventoryServerLen bounds a person-set server shown to the parent
	// (the child sends a longer one as hidden).
	maxInventoryServerLen = 256
	// maxRemoteNameLen bounds one remote variable name (the child leaves a
	// longer one out and counts it).
	maxRemoteNameLen = 128
	// maxRemoteCount bounds the count of names a profile may claim.
	maxRemoteCount = 100000
	// configFutureSlack is how far after the hub's clock a time may lie.
	configFutureSlack = 24 * time.Hour
)

// configEarliest is the earliest time a config block may carry.
var configEarliest = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// sanitizeInventoryConfig checks every profile's config block of inv in
// place, judged against now. It first clears ConfigInvalid (only the hub sets
// it), then drops each block that breaks a rule of section 4.8 and marks its
// profile ConfigInvalid. The blocks, in the order sent, may name at most
// MaxRemoteNamesTotal remote names together: a block that would pass that
// total is dropped too. It returns the names of the profiles whose block it dropped, for
// the log; a profile name that breaks the name rule is returned as
// "(invalid name)", so no child text reaches the log.
func sanitizeInventoryConfig(inv *InventoryResult, now time.Time) []string {
	if inv == nil {
		return nil
	}
	var dropped []string
	drop := func(i int) {
		p := &inv.Profiles[i]
		p.Config = nil
		p.ConfigInvalid = true
		name := p.Name
		if !profile.ValidName(name) {
			name = "(invalid name)"
		}
		dropped = append(dropped, name)
	}
	total := 0
	for i := range inv.Profiles {
		p := &inv.Profiles[i]
		p.ConfigInvalid = false
		if p.Config == nil {
			continue
		}
		if !validInventoryConfig(p.Config, now) || total+len(p.Config.RemoteNames) > MaxRemoteNamesTotal {
			drop(i)
			continue
		}
		total += len(p.Config.RemoteNames)
	}
	return dropped
}

// validInventoryConfig reports whether c passes every per-profile rule of
// section 4.8.
func validInventoryConfig(c *InventoryConfig, now time.Time) bool {
	if c.Type != profile.SourceConfigServer {
		return false
	}
	if !configsrc.ValidSegment(c.App) || !configsrc.ValidSegment(c.Env) {
		return false
	}
	parent := false
	switch c.SetBy {
	case ConfigSetByParent:
		parent = true
	case ConfigSetByLocal:
	default:
		return false
	}
	if !validInventoryServer(c, parent) {
		return false
	}
	if c.NeedsAccept && !parent {
		return false
	}
	if !validInventoryKey(c, parent) {
		return false
	}
	if c.LastError != "" && !slices.Contains(configsrc.ErrorCodes, c.LastError) {
		return false
	}
	for _, at := range []*time.Time{c.LastOkAt, c.CachedAt, c.LastErrorAt} {
		if at != nil && (at.Before(configEarliest) || at.After(now.Add(configFutureSlack))) {
			return false
		}
	}
	if parent && c.KeyState == configsrc.KeyMissing && !closedGateBlock(c) {
		return false
	}
	return validRemoteNames(c)
}

// validInventoryServer checks the server by who set the source: a
// parent-set server follows the attach rule and is never hidden; a
// person-set one is either hidden (empty) or a display string of at most 256
// printable ASCII bytes in NormalizeServer's form (https, or http to a
// loopback host; NormalizeServer refuses '|').
func validInventoryServer(c *InventoryConfig, parent bool) bool {
	if parent {
		return !c.ServerHidden && configsrc.ValidAttachServer(c.Server) == nil
	}
	if c.ServerHidden {
		return c.Server == ""
	}
	s := c.Server
	if s == "" || len(s) > maxInventoryServerLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	norm, err := configsrc.NormalizeServer(s)
	return err == nil && norm == s
}

// validInventoryKey checks the key state and its scope: a scope only with
// stored; a parent-set source only stored (scope app) or missing.
func validInventoryKey(c *InventoryConfig, parent bool) bool {
	switch c.KeyState {
	case configsrc.KeyStored:
		switch c.KeyScope {
		case configsrc.ScopeApp:
		case configsrc.ScopeServer:
			if parent {
				return false
			}
		default:
			return false
		}
		return true
	case configsrc.KeyMissing:
	case configsrc.KeyEnv, configsrc.KeyUnknown:
		if parent {
			return false
		}
	default:
		return false
	}
	return c.KeyScope == ""
}

// closedGateBlock reports whether c carries nothing a parent-set source with
// a closed gate may not report (section 4.3): no cache, no names, no times,
// no error.
func closedGateBlock(c *InventoryConfig) bool {
	return c.NoCache && c.RemoteCount == 0 && len(c.RemoteNames) == 0 && !c.RemoteNamesCut &&
		c.CachedAt == nil && c.LastOkAt == nil && c.LastError == "" && c.LastErrorAt == nil
}

// validRemoteNames checks the names and the count: sorted, unique, each a
// valid variable name outside envmgr's ENVMGR_ namespace and at most 128
// bytes, at most MaxRemoteNames; the count at least the names and at most
// maxRemoteCount; the cut flag only when the count exceeds the names.
func validRemoteNames(c *InventoryConfig) bool {
	names := c.RemoteNames
	if len(names) > MaxRemoteNames {
		return false
	}
	for i, n := range names {
		if len(n) > maxRemoteNameLen || !profile.ValidVar(n) || shell.Reserved(n) {
			return false
		}
		if i > 0 && names[i-1] >= n {
			return false
		}
	}
	if c.RemoteCount < len(names) || c.RemoteCount > maxRemoteCount {
		return false
	}
	return !c.RemoteNamesCut || c.RemoteCount > len(names)
}

// logInvalidConfig logs one line per profile whose config block the hub
// dropped; no child text but a valid profile name.
func (h *Hub) logInvalidConfig(agent string, dropped []string) {
	for _, name := range dropped {
		h.log.Printf("agent=%s inventory: invalid config block for profile %s", agent, name)
	}
}
