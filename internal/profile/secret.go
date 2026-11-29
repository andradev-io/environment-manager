package profile

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// ProviderGopass is the only supported SecretRef.Provider.
const ProviderGopass = "gopass"

// SecretRef points at a secret held by an external provider. It holds a name,
// never a value.
type SecretRef struct {
	Provider string `json:"provider"`
	Path     string `json:"path"`
	// Field names one field of the secret; "" means the password (first line).
	Field string `json:"field,omitempty"`
}

// Validate checks the provider, the path and the field.
func (r SecretRef) Validate() error {
	if r.Provider != ProviderGopass {
		return fmt.Errorf("unknown secret provider %q", r.Provider)
	}
	if r.Path == "" {
		return errors.New("secret path is empty")
	}
	if hasControl(r.Path) || hasControl(r.Field) {
		return errors.New("secret path and field cannot contain control characters")
	}
	if strings.HasPrefix(r.Field, "-") {
		return fmt.Errorf("secret field %q cannot start with \"-\"", r.Field)
	}
	return nil
}

// Describe names the reference for messages, e.g. "gopass work/api/dev" or
// "gopass work/db/dev field username".
func (r SecretRef) Describe() string {
	if r.Field == "" {
		return r.Provider + " " + r.Path
	}
	return r.Provider + " " + r.Path + " field " + r.Field
}

func hasControl(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }
