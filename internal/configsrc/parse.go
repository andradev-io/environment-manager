package configsrc

import (
	"fmt"
	"strings"
)

// validVar mirrors profile.ValidVar (kept local so this package stays a leaf).
func validVar(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// ParseEnv parses the server's `?format=env` body: KEY=value lines, '#'
// comments, optional "export ", single or double quotes. Keys that are not
// valid variable names, use the reserved ENVMGR_ prefix, or are on the unsafe
// list (Unsafe), are returned in skipped instead of failing the whole
// response.
func ParseEnv(body string) (vars map[string]string, skipped []string, err error) {
	vars = map[string]string{}
	body = strings.TrimPrefix(body, "\xef\xbb\xbf")
	for i, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" || line[0] == '#' {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export"); ok && rest != "" && (rest[0] == ' ' || rest[0] == '\t') {
			line = strings.TrimSpace(rest)
		}
		key, val, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, nil, fmt.Errorf("config server sent an invalid .env line %d (expected KEY=value)", i+1)
		}
		v, perr := parseValue(strings.TrimSpace(val))
		if perr != nil {
			return nil, nil, fmt.Errorf("config server .env line %d: %w", i+1, perr)
		}
		if !validVar(key) || strings.HasPrefix(strings.ToUpper(key), "ENVMGR_") || Unsafe(key) {
			skipped = append(skipped, key)
			continue
		}
		vars[key] = v
	}
	return vars, skipped, nil
}

func parseValue(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	q := s[0]
	if q != '"' && q != '\'' {
		// Unquoted: an inline " #" starts a comment.
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		return s, nil
	}
	var sb strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c == q {
			return sb.String(), nil
		}
		if q == '"' && c == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case '"':
				sb.WriteByte('"')
			case '\\':
				sb.WriteByte('\\')
			default:
				sb.WriteByte('\\')
				sb.WriteByte(s[i])
			}
			continue
		}
		sb.WriteByte(c)
	}
	return "", fmt.Errorf("unterminated quoted value")
}
