package dotfiles

import (
	"bytes"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// redactWriter passes git's output on with the secrets of the sources
// replaced. It streams: what it writes at once is everything except a tail
// that could be the start of a secret (held until the next write shows
// whether it is one), so progress lines ("\r") and partial lines reach the
// terminal right away, and a secret split over two writes is still caught.
// Matching ignores ASCII case. Close (after git ended) writes the held tail;
// a held tail of 3 or more bytes is the cut start of a secret and becomes
// "***".
type redactWriter struct {
	mu   sync.Mutex
	w    io.Writer
	subs []redaction // longest needle first
	buf  []byte
}

type redaction struct{ needle, repl []byte }

// newRedactWriter redacts the sources (clone sources, remote URLs) in what is
// written to w. With nothing to redact it still hides nothing and holds
// nothing.
func newRedactWriter(w io.Writer, sources ...string) *redactWriter {
	if w == nil {
		w = io.Discard
	}
	return &redactWriter{w: w, subs: redactions(sources...)}
}

func (r *redactWriter) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	out, rest := r.scan(r.buf, false)
	r.buf = append(r.buf[:0:0], rest...)
	if len(out) > 0 {
		if _, err := r.w.Write(out); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

// Close writes what is held; nothing more is expected.
func (r *redactWriter) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	out, _ := r.scan(r.buf, true)
	r.buf = nil
	if len(out) == 0 {
		return nil
	}
	_, err := r.w.Write(out)
	return err
}

// scan replaces every whole needle in b and returns what may be written and
// the tail to hold (from the first place where the rest of b is a proper
// prefix of a needle). With final, nothing is held.
func (r *redactWriter) scan(b []byte, final bool) (out, rest []byte) {
	out = make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if s, ok := r.matchAt(b, i); ok {
			out = append(out, s.repl...)
			i += len(s.needle)
			continue
		}
		if r.prefixAt(b, i) {
			if !final {
				return out, b[i:]
			}
			if len(b)-i >= 3 {
				return append(out, "***"...), nil
			}
		}
		out = append(out, b[i])
		i++
	}
	return out, nil
}

func (r *redactWriter) matchAt(b []byte, i int) (redaction, bool) {
	for _, s := range r.subs {
		if len(b)-i >= len(s.needle) && bytes.EqualFold(b[i:i+len(s.needle)], s.needle) {
			return s, true
		}
	}
	return redaction{}, false
}

// prefixAt reports whether b[i:] is shorter than a needle and starts it.
func (r *redactWriter) prefixAt(b []byte, i int) bool {
	n := len(b) - i
	for _, s := range r.subs {
		if n < len(s.needle) && bytes.EqualFold(b[i:], s.needle[:n]) {
			return true
		}
	}
	return false
}

// redactions lists what is replaced for each source: the source as given
// (and trimmed) by RedactSource's text, and each secret part (secretParts)
// on its own, as written and percent-decoded, by "***", so that the source
// re-spelled by git (a "/" or ".git" added, the password left out) loses its
// secrets too.
func redactions(sources ...string) []redaction {
	seen := map[string]bool{}
	var subs []redaction
	add := func(needle, repl string) {
		k := strings.ToLower(needle)
		if needle == "" || seen[k] || strings.EqualFold(needle, repl) {
			return
		}
		seen[k] = true
		subs = append(subs, redaction{[]byte(needle), []byte(repl)})
	}
	for _, src := range sources {
		for _, s := range []string{src, strings.TrimSpace(src)} {
			if red := RedactSource(s); red != s {
				add(s, red)
			}
		}
		for _, p := range secretParts(src) {
			add(p, "***")
			if d, err := url.PathUnescape(p); err == nil {
				add(d, "***")
			}
			if d, err := url.QueryUnescape(p); err == nil {
				add(d, "***")
			}
		}
	}
	sort.SliceStable(subs, func(i, j int) bool { return len(subs[i].needle) > len(subs[j].needle) })
	return subs
}

// secretParts are the parts of a source that RedactSource hides: the
// userinfo it replaces and its password (the part after the first ':'), each
// query value and bare query word, and the fragment.
func secretParts(source string) []string {
	var parts []string
	userinfo := func(u string) {
		parts = append(parts, u)
		if _, pw, ok := strings.Cut(u, ":"); ok {
			parts = append(parts, pw)
		}
	}
	i := strings.Index(source, "://")
	if i < 0 {
		end := strings.IndexAny(source, `/\`)
		if end < 0 {
			end = len(source)
		}
		if at := strings.LastIndex(source[:end], "@"); at >= 0 && strings.Contains(source[:at], ":") {
			userinfo(source[:at])
		}
		return nonEmpty(parts)
	}
	scheme, rest := source[:i], source[i+3:]
	authEnd := strings.IndexAny(rest, "/?#")
	if authEnd < 0 {
		authEnd = len(rest)
	}
	authority, tail := rest[:authEnd], rest[authEnd:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		user := authority[:at]
		s := strings.ToLower(strings.TrimSpace(scheme))
		keep := (s == "ssh" || s == "git+ssh" || s == "ssh+git") && user != "" && !strings.ContainsAny(user, ":%")
		if !keep {
			userinfo(user)
		}
	}
	path, fragment, _ := strings.Cut(tail, "#")
	_, query, hasQuery := strings.Cut(path, "?")
	if hasQuery {
		for _, param := range strings.Split(query, "&") {
			if _, v, ok := strings.Cut(param, "="); ok {
				parts = append(parts, v)
			} else {
				parts = append(parts, param)
			}
		}
	}
	parts = append(parts, fragment)
	return nonEmpty(parts)
}

func nonEmpty(list []string) []string {
	out := list[:0]
	for _, s := range list {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}
