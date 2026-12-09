package dotfiles

import "errors"

// Plan ids (admin panel phase E, section 4 of the design note). A plan id is
// stateless and deterministic: sha256, in lower-case hex, over a tagged,
// length-prefixed encoding of everything a link would act on (the packages
// --expect-plan precedent, re-implemented here: internal/dotfiles never
// imports internal/packages). Any change to its inputs changes it, so it
// needs no storage and has no expiry. It is computed only on the machine
// that links; everything else treats it as opaque text of this form.

// ErrPlanChanged is returned (wrapped) by Link with LinkOptions.ExpectPlan
// when the plan id of the current plan is another one. Nothing was written;
// the result holds the new plan and its id.
var ErrPlanChanged = errors.New("the plan changed")

// PlanIDLen is the length of a plan id: a sha256 in hex.
const PlanIDLen = 64

// ValidPlanID reports whether id has the form of a plan id: exactly 64
// lower-case hexadecimal digits. It says nothing about which plan it names.
func ValidPlanID(id string) bool {
	if len(id) != PlanIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// errPlanIDNotImplemented answers a Link that asks for a plan id
// (WantPlanID, ExpectPlan) until the plan id is built (phase E, E-1). Such a
// Link takes no lock and writes nothing.
var errPlanIDNotImplemented = errors.New("dotfiles: plan ids are not implemented in this build")
