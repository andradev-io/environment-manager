package profile

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// SecretsMarker is the variable name written into "vars" of every profile
// file that has secret references. Versions without reference support check
// every vars key against ^[A-Za-z_][A-Za-z0-9_]*$, so they refuse to load
// such a file instead of activating it without its secrets (and leaving
// whatever value the shell already had). New code adds it on save and strips
// it on load; it never appears in Profile.Vars in memory.
const SecretsMarker = "!requires-secrets"

// reservedVarPrefix mirrors internal/shell's reserved prefix (shell imports
// this package, so it cannot be imported here). Compared case-insensitively.
const reservedVarPrefix = "ENVMGR_"

// ErrResolvedSave is returned when a profile carrying resolved secret values
// is passed to Save: those values must never reach disk.
var ErrResolvedSave = errors.New("refusing to save a profile with resolved secret values")

// HasSecrets reports whether the profile has at least one secret reference.
func (p Profile) HasSecrets() bool { return len(p.Secrets) > 0 }

// Resolved returns a copy of p for activation: values (the resolved secrets)
// merged over the literals into a new Vars map, no references, and marked so
// that Save refuses it. p itself is not changed.
func (p Profile) Resolved(values map[string]string) Profile {
	out := p
	out.Vars = make(map[string]string, len(p.Vars)+len(values))
	for k, v := range p.Vars {
		out.Vars[k] = v
	}
	for k, v := range values {
		out.Vars[k] = v
	}
	out.Secrets = nil
	out.Hosts = copyHosts(p.Hosts)
	if p.Source != nil {
		src := *p.Source
		out.Source = &src
	}
	out.resolved = true
	out.rev = p.Revision()
	return out
}

func copyHosts(in []HostEntry) []HostEntry {
	if in == nil {
		return nil
	}
	out := make([]HostEntry, len(in))
	for i, e := range in {
		out[i] = HostEntry{IP: e.IP, Names: append([]string(nil), e.Names...), Comment: e.Comment}
	}
	return out
}

// validateSecrets checks every reference and its variable name. Names are
// compared with the literals case-insensitively on every platform: Windows
// environment names are case-insensitive and profiles travel between
// machines, so "api_key" and "API_KEY" would be the same variable there.
func (p Profile) validateSecrets() error {
	taken := map[string]string{}
	for k := range p.Vars {
		taken[strings.ToUpper(k)] = k
	}
	for _, k := range sortedSecretNames(p.Secrets) {
		if err := checkSecretName(k, taken); err != nil {
			return err
		}
		taken[strings.ToUpper(k)] = k
		if err := p.Secrets[k].Validate(); err != nil {
			return fmt.Errorf("secret reference %s: %w", k, err)
		}
	}
	return nil
}

func checkSecretName(k string, taken map[string]string) error {
	if !ValidVar(k) {
		return fmt.Errorf("invalid variable name %q", k)
	}
	if strings.HasPrefix(strings.ToUpper(k), reservedVarPrefix) {
		return fmt.Errorf("variable %q uses the reserved %s prefix", k, reservedVarPrefix)
	}
	if other, ok := taken[strings.ToUpper(k)]; ok {
		return fmt.Errorf("variable %q is both a literal (%q) and a secret reference; a name is one or the other", k, other)
	}
	return nil
}

// SameVariable returns the names of p's literals and references that equal
// key ignoring case, sorted. A reference is checked against them in any case
// (see validateSecrets), so replacing one means removing them.
func (p Profile) SameVariable(key string) (literals, references []string) {
	for k := range p.Vars {
		if strings.EqualFold(k, key) {
			literals = append(literals, k)
		}
	}
	for k := range p.Secrets {
		if strings.EqualFold(k, key) {
			references = append(references, k)
		}
	}
	sort.Strings(literals)
	sort.Strings(references)
	return literals, references
}

func sortedSecretNames(m map[string]SecretRef) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// withSecretsMarker returns the vars to write to disk: a new map holding the
// literals plus the marker when the profile has references.
func withSecretsMarker(p Profile) map[string]string {
	out := make(map[string]string, len(p.Vars)+1)
	for k, v := range p.Vars {
		out[k] = v
	}
	if p.HasSecrets() {
		out[SecretsMarker] = ""
	}
	return out
}

// withoutSecretsMarker returns the vars read from disk without the marker,
// in a new map. It fails closed on a file whose marker and references
// disagree: a marker without references means the references were lost
// (activating it would silently keep the shell's old values). References
// without the marker (a hand-written file) load: new code handles them, and
// the next save adds the marker.
func withoutSecretsMarker(name string, vars map[string]string, hasSecrets bool) (map[string]string, error) {
	value, marked := vars[SecretsMarker]
	if marked && value != "" {
		return nil, fmt.Errorf("profile %q: invalid %s marker", name, SecretsMarker)
	}
	if marked && !hasSecrets {
		return nil, fmt.Errorf("profile %q is marked as having secret references but has none (damaged file?); refusing to load it so it is never activated without them", name)
	}
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		if k != SecretsMarker {
			out[k] = v
		}
	}
	return out, nil
}
