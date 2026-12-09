package remote

import "errors"

// errDotfilesAnswerUnchecked refuses every dotfiles answer until the checks
// are built: an answer that cannot be checked is never trusted.
var errDotfilesAnswerUnchecked = errors.New("dotfiles answers are not checked in this build; refused")

// ValidateDotfilesResult checks a child's answer to a dotfiles job of op on
// the hub, before anything else reads it (admin panel phase E, section 5 of
// the design note): known enums (state, op, reason, code, from
// dotfiles_proto.go); the limits (CheckLimits); every string unchanged by
// dotfiles.Printable; planId 64-hex where required; Head, From and To
// 12-hex; Upstream without ':', '@' or '\'; Target empty or starting exactly
// with "~/" or "~\" with no ".." element; Name and Backup without '/', '\'
// or ':' and not "." or ".."; Src not absolute (no leading '/' or '\', no
// drive letter, no \\host form) with no ".." element; Dest printable and
// capped only. A failing answer becomes CodeInvalidAnswer (502).
//
// Stub (phase E contracts): it refuses every answer. Work package E-3 builds
// it.
func ValidateDotfilesResult(op string, res Result) error {
	return errDotfilesAnswerUnchecked
}

// DotfilesErrorText is the hub's fixed text for a dotfiles result code; it
// replaces the child's Error text, which never reaches the API, the audit
// log, a webhook or the hub log.
//
// Stub (phase E contracts): one generic text for every code. Work package
// E-3 gives each code its own text.
func DotfilesErrorText(code string) string {
	return "the dotfiles operation failed on the machine; see the agent log there"
}
