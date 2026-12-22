package configsrc

import "time"

// Stat describes the cached copy of server/app/env without returning any
// value (for `envmgr config status`).
//
// The entry is read through the same checks as Get and Load: names a config
// server may not set are not counted, and exists is false when there is no
// usable copy (no file, an unreadable or foreign file, or a copy over the
// limits, which would be refused). fetchedAt is when the copy was fetched (as
// stored, UTC), age is CacheAge(fetchedAt, now) (never negative) and varCount
// is the number of variables Get would serve. Compare age with CacheMaxAge()
// to tell whether the copy would still be served when the server is
// unavailable. When exists is false the other results are zero.
func (c Cache) Stat(server, app, env string, now time.Time) (exists bool, fetchedAt time.Time, age time.Duration, varCount int) {
	e, err := c.Load(server, app, env)
	if err != nil {
		return false, time.Time{}, 0, 0
	}
	return true, e.FetchedAt, CacheAge(e.FetchedAt, now), len(e.Vars)
}
