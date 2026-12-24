package configsrc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Formats the config server can answer in (?format=).
const (
	FormatEnv  = "env"
	FormatJSON = "json"
	FormatYAML = "yaml"
)

// ErrNoConfigKey: the configuration has no such key.
var ErrNoConfigKey = errors.New("no such key in the configuration")

var rawAccept = map[string]string{
	FormatEnv:  "text/plain",
	FormatJSON: "application/json",
	FormatYAML: "application/yaml",
}

// ValidFormat reports whether FetchRaw knows the format.
func ValidFormat(format string) bool { return rawAccept[format] != "" }

// FetchRaw reads a configuration and returns the server's own text in format,
// unchanged. It follows Fetch's rules (key header, no redirects, size cap,
// redacted errors) but not its variable rules: names are not filtered, so the
// result is for printing, never for setting variables. server must already be
// normalized.
func (c *Client) FetchRaw(ctx context.Context, server, app, env, key, format string) ([]byte, error) {
	accept := rawAccept[format]
	if accept == "" {
		return nil, fmt.Errorf("unknown format %q: use env, json or yaml", format)
	}
	body, err := c.get(ctx, server, app, env, key, format, accept)
	if err != nil {
		return nil, err
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
	// A proxy's login page can come with a 200: do not pass it on as
	// configuration. The messages carry nothing of the body.
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
		return nil, fmt.Errorf("config server sent a web page instead of %s", format)
	}
	switch format {
	case FormatJSON:
		if !json.Valid(body) {
			return nil, errors.New("config server sent invalid JSON")
		}
	case FormatEnv:
		if _, _, err := ParseEnv(string(body)); err != nil {
			return nil, err
		}
	}
	return body, nil
}

// LookupJSON finds path in a JSON document: a key, or keys joined by dots,
// with a number for a list item (database.connectionString, list.0). A key
// that itself holds dots matches as written, before the dots split it. A
// scalar is returned as its raw text (a string without quotes, a number as
// the server wrote it), an object or a list as indented JSON in the server's
// key order.
func LookupJSON(doc []byte, path string) (string, error) {
	v, ok := lookup(doc, path)
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrNoConfigKey, path)
	}
	v = bytes.TrimSpace(v)
	switch v[0] {
	case '"':
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", errors.New("config server sent invalid JSON")
		}
		return s, nil
	case '{', '[':
		var out bytes.Buffer
		if err := json.Indent(&out, v, "", "  "); err != nil {
			return "", errors.New("config server sent invalid JSON")
		}
		return out.String(), nil
	}
	return string(v), nil
}

func lookup(doc json.RawMessage, path string) (json.RawMessage, bool) {
	child := children(doc)
	if v, ok := child(path); ok {
		return v, true
	}
	for i := range len(path) {
		if path[i] != '.' {
			continue
		}
		if v, ok := child(path[:i]); ok {
			if found, ok := lookup(v, path[i+1:]); ok {
				return found, true
			}
		}
	}
	return nil, false
}

// children gives access to the direct children of an object or a list;
// anything else has none.
func children(doc json.RawMessage) func(string) (json.RawMessage, bool) {
	none := func(string) (json.RawMessage, bool) { return nil, false }
	switch t := strings.TrimSpace(string(doc)); {
	case strings.HasPrefix(t, "{"):
		var m map[string]json.RawMessage
		if json.Unmarshal(doc, &m) != nil {
			return none
		}
		return func(k string) (json.RawMessage, bool) { v, ok := m[k]; return v, ok }
	case strings.HasPrefix(t, "["):
		var l []json.RawMessage
		if json.Unmarshal(doc, &l) != nil {
			return none
		}
		return func(k string) (json.RawMessage, bool) {
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(l) || strconv.Itoa(i) != k {
				return nil, false
			}
			return l[i], true
		}
	}
	return none
}
