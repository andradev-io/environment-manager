package profile

// The mark rule of a config-server source (phase G, G3): the one place that
// sets, clears and accepts a parent-set source. profileops (local commands)
// and the agent (internal/remote) both call these pure helpers under the
// store lock; none of them touches Vars, Secrets or Hosts.

// AttachSource sets the profile's source to src and its SourceFromParent
// mark to fromParent, and reports whether either changed. A local write
// passes false (the source becomes the person's own); config.attach passes
// true. It does not touch RemoteWritten: the caller marks a parent write.
func (p *Profile) AttachSource(src Source, fromParent bool) (changed bool) {
	changed = p.Source == nil || *p.Source != src || p.SourceFromParent != fromParent
	s := src
	p.Source = &s
	p.SourceFromParent = fromParent
	return changed
}

// DetachSource removes the source and its mark and reports whether the
// profile had a source. Local variables, secrets and hosts stay.
func (p *Profile) DetachSource() (changed bool) {
	changed = p.Source != nil || p.SourceFromParent
	p.Source = nil
	p.SourceFromParent = false
	return changed
}

// AcceptParentValues clears RemoteWritten, the person's acceptance of the
// values a parent chose, and reports whether it was set. Source,
// SourceFromParent, Vars and Hosts stay. Callers (profileops) allow it only
// for a profile with a parent-set source; it is never a general way to clear
// the mark.
func (p *Profile) AcceptParentValues() (changed bool) {
	changed = p.RemoteWritten
	p.RemoteWritten = false
	return changed
}
