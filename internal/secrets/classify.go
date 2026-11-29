package secrets

import (
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// showFailure is a failed `gopass show` put into a fixed envmgr message.
type showFailure struct {
	cause error
	// text says the cause and the next step. It never quotes gopass stderr:
	// a failing show (a parse error, say) may print part of the decrypted
	// entry there.
	text string
	// promptMayHelp: the same read where gopass may prompt could succeed.
	promptMayHelp bool
}

// Lower-case fragments of what gopass, age and GnuPG print when an entry
// cannot be decrypted. gopass 1.17 with age: "Decryption failed: ...
// incorrect passphrase" and `failed to retrieve secret "x": failed to
// decrypt`; with GnuPG and --pinentry-mode=error: "decryption failed: No
// secret key" or "No pinentry".
var decryptMarkers = []string{
	"failed to decrypt", "decryption failed", "incorrect passphrase", "bad passphrase",
	"no secret key", "no pinentry", "inappropriate ioctl",
}

// Fixed texts of the gopass 1.17 show command (internal/store/err.go).
const (
	noPasswordMarker = "no password to display"    // ErrNoPassword
	noKeyMarker      = "key not found"             // ErrNoKey ("key not found in entry")
	notInStoreMarker = "not in the password store" // ErrNotFound
)

// classifyShow tells what a failed show means from stderr (empty for an
// Interactive read, whose stderr is the terminal).
func classifyShow(stderr []byte, exitCode int, ref profile.SecretRef, interactive bool) showFailure {
	text := strings.ToLower(string(stderr))
	switch {
	case !interactive && containsAny(text, decryptMarkers):
		return showFailure{ErrDecrypt, "gopass could not decrypt it without prompting: the key is locked or needs a passphrase (or is not a recipient)", true}
	case ref.Field == "" && strings.Contains(text, noPasswordMarker):
		return showFailure{ErrNoPassword, "the entry has no password (its first line is empty): reference one of its fields with envmgr secrets ref --field", false}
	case ref.Field != "" && strings.Contains(text, noKeyMarker):
		return showFailure{ErrFieldNotFound, fmt.Sprintf("the entry has no field %q: check the field names with `gopass show` and fix the reference with envmgr secrets ref", ref.Field), false}
	case strings.Contains(text, notInStoreMarker):
		return showFailure{ErrPathNotFound, "the entry disappeared after it was listed: check it with `gopass ls`", false}
	case interactive:
		return showFailure{ErrReadFailed, fmt.Sprintf("gopass failed (exit code %d, its message is above): check the entry and the field with `gopass show`", exitCode), false}
	default:
		return showFailure{ErrReadFailed, fmt.Sprintf("gopass could not read it without prompting (exit code %d): the key may be locked or need a passphrase, or the entry or field may be wrong; check them with `gopass show`", exitCode), true}
	}
}

func (f showFailure) refError(name string, ref profile.SecretRef) *RefError {
	return &RefError{Var: name, Ref: ref, Cause: f.cause, Detail: f.text, msg: refPrefix(name, ref) + f.text, promptMayHelp: f.promptMayHelp}
}
