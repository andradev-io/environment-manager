package pkgrequest

// Transition reports whether a child writer (the agent, `envmgr packages
// pending`, a cancel, the sweep) may move a record from state from to state
// to with reason: nil when the table of section 3 allows it and reason is one
// of ReasonsByState[to] for that move, else an error naming both states. A
// final state never moves, and a hub-only state or reason is never a child's.
func Transition(from, to, reason string) error {
	return ErrNotImplemented
}
