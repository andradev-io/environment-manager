package remote

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// The inventory's config block (phase G, section 4.3): for every profile with
// a config-server source, where it points, who set it, the key state, the
// fetch results and the remote variable names, read from three files only
// (the profile, the status file, the cache). The agent never looks up a key,
// never reads the credential store and never contacts a config server here:
// a credential-store read from a background agent can show an unlock dialog,
// and a fetch would contact a server the person did not ask for (decision
// G3-5). No value ever leaves the cache: Cache.Get reads them into memory and
// only the names are kept.

// The status readers of configsrc (status.go), package variables so tests can
// stand in for the files. dir is always the envmgr home (Store.Dir).
var (
	readConfigStatus       = configsrc.ReadStatus
	readConfigServerStatus = configsrc.ReadServerStatus
	configLoginRecorded    = configsrc.LoginRecorded
)

// Child-side bounds of the block, so the hub's configInvalid only ever means
// a hostile or broken child (section 4.8).
const (
	// maxInventoryServer is the longest server URL sent; a longer person-set
	// server goes as ServerHidden.
	maxInventoryServer = 256
	// maxRemoteName is the longest remote variable name listed; a longer one
	// is counted but not listed (RemoteNamesCut).
	maxRemoteName = 128
)

// inventoryTimeFloor is the earliest time the block carries (the hub refuses
// older ones); inventoryTimeSlack how far past now a time may lie.
var inventoryTimeFloor = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

const inventoryTimeSlack = 24 * time.Hour

// addInventoryConfig fills the config block of every profile of inv that has
// a source. profiles are the stored profiles, by name, as read for inv. The
// remote names are shared out in name order: each profile takes at most
// MaxRemoteNames, and once MaxRemoteNamesTotal names are listed in the
// inventory the rest keep their count only (RemoteNamesCut).
func addInventoryConfig(dir string, inv []InventoryProfile, profiles map[string]profile.Profile, now time.Time) {
	order := make([]int, 0, len(inv))
	for i := range inv {
		if p, ok := profiles[inv[i].Name]; ok && p.Source != nil {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return inv[order[a]].Name < inv[order[b]].Name })
	budget := MaxRemoteNamesTotal
	for _, i := range order {
		c := inventoryConfigFor(dir, profiles[inv[i].Name], now, &budget)
		inv[i].Config = &c
	}
}

// inventoryConfigFor is the block of p (which has a source). budget is the
// number of names the inventory may still list; it is reduced by the names
// this block lists.
func inventoryConfigFor(dir string, p profile.Profile, now time.Time, budget *int) InventoryConfig {
	src := *p.Source
	c := InventoryConfig{
		Type:        profile.SourceConfigServer,
		Server:      src.Server,
		App:         src.App,
		Env:         src.Env,
		SetBy:       ConfigSetByLocal,
		RemoteNames: []string{},
	}
	if p.SourceFromParent {
		// A parent-set server passed the attach rule and is sent as stored;
		// one that fails it (a hand-edited file) is dropped by the hub
		// (configInvalid), and fetches nothing here either.
		c.SetBy = ConfigSetByParent
		c.NeedsAccept = p.RemoteWritten
		if !configLoginRecorded(dir, src.Server, src.App, src.Env) {
			// The gate is closed: no cache or status field at all, so a
			// parent cannot read back what the person's own profiles, the
			// environment key or a server-wide key fetched for an account it
			// picked (threat 3a).
			c.KeyState = configsrc.KeyMissing
			c.NoCache = true
			return c
		}
		c.KeyState, c.KeyScope = configsrc.KeyStored, configsrc.ScopeApp
	} else {
		if !displayableServer(src.Server) {
			c.Server, c.ServerHidden = "", true
		}
		c.KeyState, c.KeyScope = localKeyStateScope(dir, src)
	}
	if st, ok := readConfigStatus(dir, src.Server, src.App, src.Env); ok {
		c.LastOkAt = boundedTime(st.LastOkAt, now)
		if validErrorCode(st.LastError) {
			c.LastError = st.LastError
			c.LastErrorAt = boundedTime(st.LastErrorAt, now)
		}
	}
	vars, at, ok := (configsrc.Cache{Dir: dir}).Get(src.Server, src.App, src.Env)
	if !ok {
		c.NoCache = true
		return c
	}
	c.CachedAt = boundedTime(&at, now)
	c.RemoteCount, c.RemoteNames, c.RemoteNamesCut = remoteNames(vars, budget)
	return c
}

// remoteNames returns the count of the names a profile may carry (valid
// names without the ENVMGR_ prefix, Cache.Get's rule checked again), the
// sorted names listed (at most MaxRemoteNames, at most *budget, none longer
// than maxRemoteName bytes) and whether some were left out. The values are
// not looked at.
func remoteNames(vars map[string]string, budget *int) (count int, names []string, cut bool) {
	all := make([]string, 0, len(vars))
	for k := range vars {
		if !profile.ValidVar(k) || strings.HasPrefix(strings.ToUpper(k), "ENVMGR_") {
			continue
		}
		all = append(all, k)
	}
	sort.Strings(all)
	limit := min(MaxRemoteNames, max(*budget, 0))
	names = make([]string, 0, min(len(all), limit))
	for _, k := range all {
		if len(k) > maxRemoteName || len(names) >= limit {
			cut = true
			continue
		}
		names = append(names, k)
	}
	*budget -= len(names)
	return len(all), names, cut
}

// localKeyState is the key state of a source the person set, without its
// scope (localKeyStateScope).
func localKeyState(dir string, src profile.Source) string {
	state, _ := localKeyStateScope(dir, src)
	return state
}

// localKeyStateScope is the key state of a source the person set: from the
// newer (by KeyAt) of its app/env status entry and its server's server-wide
// entry, the server-wide one winning a tie (a stored server-wide key counts
// for every app/env of that server; a server-wide missing only when the
// app/env entry is not newer); unknown when neither exists. A state or scope
// outside the known lists reads as unknown, or as no scope.
func localKeyStateScope(dir string, src profile.Source) (state, scope string) {
	app, okApp := readConfigStatus(dir, src.Server, src.App, src.Env)
	srv, okSrv := readConfigServerStatus(dir, src.Server)
	switch {
	case okSrv && (!okApp || !app.KeyAt.After(srv.KeyAt)):
		switch srv.KeyState {
		case configsrc.KeyStored:
			return configsrc.KeyStored, configsrc.ScopeServer
		case configsrc.KeyMissing:
			return configsrc.KeyMissing, ""
		}
		// A server-wide entry holds no other state; read the app/env one.
		if okApp {
			return observedKeyState(app)
		}
		return configsrc.KeyUnknown, ""
	case okApp:
		return observedKeyState(app)
	}
	return configsrc.KeyUnknown, ""
}

// observedKeyState is the observed key state of an app/env status entry, the
// scope only with stored and only app or server.
func observedKeyState(st configsrc.Status) (state, scope string) {
	switch st.KeyState {
	case configsrc.KeyStored:
		if st.KeyScope == configsrc.ScopeApp || st.KeyScope == configsrc.ScopeServer {
			return configsrc.KeyStored, st.KeyScope
		}
		return configsrc.KeyStored, ""
	case configsrc.KeyEnv, configsrc.KeyMissing:
		return st.KeyState, ""
	}
	return configsrc.KeyUnknown, ""
}

// parentKeyState is the key state of a source a parent set: stored only when
// the person saved a key for exactly its account (the login record; the
// exact-account gate of section 4.5), else missing. A server-wide entry is
// never read for it.
func parentKeyState(dir string, src profile.Source) string {
	if configLoginRecorded(dir, src.Server, src.App, src.Env) {
		return configsrc.KeyStored
	}
	return configsrc.KeyMissing
}

// displayableServer reports whether a person-set server may be shown as it
// is: at most maxInventoryServer bytes of printable ASCII (0x21-0x7e). The
// CLI allows longer URLs and a host kept in Unicode; those go as
// ServerHidden.
func displayableServer(s string) bool {
	if s == "" || len(s) > maxInventoryServer {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// validErrorCode reports whether code is one of configsrc.ErrorCodes.
func validErrorCode(code string) bool {
	return code != "" && slices.Contains(configsrc.ErrorCodes, code)
}

// boundedTime is t in UTC when it lies between inventoryTimeFloor and a day
// after now (the hub's rule), else nil.
func boundedTime(t *time.Time, now time.Time) *time.Time {
	if t == nil || t.IsZero() || t.Before(inventoryTimeFloor) || t.After(now.Add(inventoryTimeSlack)) {
		return nil
	}
	u := t.UTC()
	return &u
}
