package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Revision identifies the environment content of a stored profile: its
// variables, secret references and config-server source. Hosts entries do not
// count (they never change a shell). A shell keeps the revision it applied
// (ENVMGR_REV), so a later edit of the profile is noticed without reading any
// secret or config server.
func (p Profile) Revision() string {
	if p.rev != "" {
		return p.rev
	}
	b, err := json.Marshal(struct {
		Vars    map[string]string    `json:"vars,omitempty"`
		Secrets map[string]SecretRef `json:"secrets,omitempty"`
		Source  *Source              `json:"source,omitempty"`
	}{p.Vars, p.Secrets, p.Source})
	if err != nil { // cannot happen: maps, strings and structs of strings
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// WithRevision returns a copy whose Revision is rev: a resolved profile holds
// values that are not in the stored file, so it keeps the stored revision.
func (p Profile) WithRevision(rev string) Profile {
	p.rev = rev
	return p
}
