package configsrc

import (
	"errors"
	"strings"
)

// The attach rule (phase G, decisions G3-17 and G3-18): the strict grammar a
// config-server URL must follow to travel from a parent to a child in
// config.attach. It is checked by the API body, the hub's Job.Validate, the
// hub's inventory sanitizer for a parent-set source, the child, and the
// resolver before a parent-set source fetches. A source the person sets on
// the machine keeps NormalizeServer's rule.
//
//	server   = scheme "://" host [ ":" port ] path    ; at most 256 bytes in all
//	scheme   = "https" / "http"                         ; lower case exactly
//	host     = dnsname / ipv4 / "[::1]"                 ; http: only ipv4 in 127.0.0.0/8, or "[::1]"
//	dnsname  = label *( "." label )                     ; at most 253 bytes; https only
//	label    = [a-z0-9] [ *61[a-z0-9-] [a-z0-9] ]       ; the last label is not all digits
//	ipv4     = dec "." dec "." dec "." dec              ; dec = "0" / [1-9][0-9]{0,2}, value <= 255
//	port     = [1-9] *4[0-9]                            ; 1..65535
//	path     = *( "/" segment )                         ; no empty segment, no trailing "/"
//	segment  = 1*[A-Za-z0-9._-]                         ; not "." or ".."
//
// So an accepted URL holds no byte a shell interprets, no percent-encoding,
// no user info, query or fragment, and plain http reaches only a numeric
// loopback literal (a name would go through the hosts file).

const (
	maxAttachServerLen = 256
	maxDNSNameLen      = 253
	maxLabelLen        = 63
)

// The attach rule's fixed errors name the part that failed and never echo
// the input.
var (
	errAttachLength = errors.New("config server URL must be at most 256 characters")
	errAttachScheme = errors.New("config server URL must start with https://, or http:// for 127.x.x.x or [::1]")
	errAttachHost   = errors.New("config server host must be a lower-case name of letters, digits, '-' and '.', a dotted IPv4 address or [::1]")
	errAttachHTTP   = errors.New("plain http is only allowed for 127.x.x.x or [::1]")
	errAttachPort   = errors.New("config server port must be a number from 1 to 65535")
	errAttachPath   = errors.New("config server path may hold only letters, digits, '.', '_', '-' and '/' (no empty, '.' or '..' segment, no trailing '/')")
	errAttachForm   = errors.New("config server URL is not in normalized form")
)

// ValidAttachServer reports whether s follows the attach rule; nil when it
// does. NormalizeServer(s) == s is checked after the grammar.
func ValidAttachServer(s string) error {
	if len(s) > maxAttachServerLen {
		return errAttachLength
	}
	rest, https, err := cutScheme(s)
	if err != nil {
		return err
	}
	authority, path := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		authority, path = rest[:i], rest[i:]
	}
	if err := checkAuthority(authority, https); err != nil {
		return err
	}
	if !validAttachPath(path) {
		return errAttachPath
	}
	if norm, err := NormalizeServer(s); err != nil || norm != s {
		return errAttachForm
	}
	return nil
}

// cutScheme strips "https://" or "http://" and reports which one it was.
func cutScheme(s string) (rest string, https bool, err error) {
	if r, ok := strings.CutPrefix(s, "https://"); ok {
		return r, true, nil
	}
	if r, ok := strings.CutPrefix(s, "http://"); ok {
		return r, false, nil
	}
	return "", false, errAttachScheme
}

// checkAuthority checks host [ ":" port ]; plain http takes only a loopback
// literal.
func checkAuthority(authority string, https bool) error {
	host, port, hasPort := splitHostPort(authority)
	if hasPort && !validPort(port) {
		return errAttachPort
	}
	switch {
	case host == "[::1]":
		return nil
	case validIPv4(host):
		if !https && !strings.HasPrefix(host, "127.") {
			return errAttachHTTP
		}
		return nil
	case validDNSName(host):
		if !https {
			return errAttachHTTP
		}
		return nil
	}
	return errAttachHost
}

// splitHostPort splits at the port colon: after "[::1]", or the one colon
// of any other host.
func splitHostPort(authority string) (host, port string, hasPort bool) {
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return authority, "", false
		}
		host, after := authority[:end+1], authority[end+1:]
		if p, ok := strings.CutPrefix(after, ":"); ok {
			return host, p, true
		}
		if after != "" {
			return authority, "", false // garbage after "]": the host check refuses it
		}
		return host, "", false
	}
	return strings.Cut(authority, ":")
}

// validPort is port = [1-9] *4[0-9], value 1..65535.
func validPort(p string) bool {
	if len(p) < 1 || len(p) > 5 || p[0] == '0' || !allDigits(p) {
		return false
	}
	n := 0
	for i := 0; i < len(p); i++ {
		n = n*10 + int(p[i]-'0')
	}
	return n <= 65535
}

// validIPv4 is four dec parts, dec = "0" / [1-9][0-9]{0,2}, value <= 255.
func validIPv4(h string) bool {
	parts := strings.Split(h, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if !validDecOctet(p) {
			return false
		}
	}
	return true
}

func validDecOctet(p string) bool {
	if len(p) < 1 || len(p) > 3 || !allDigits(p) || (len(p) > 1 && p[0] == '0') {
		return false
	}
	n := 0
	for i := 0; i < len(p); i++ {
		n = n*10 + int(p[i]-'0')
	}
	return n <= 255
}

// validDNSName is label *( "." label ), at most 253 bytes, whose last label
// is not all digits.
func validDNSName(h string) bool {
	if len(h) < 1 || len(h) > maxDNSNameLen {
		return false
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if !validLabel(l) {
			return false
		}
	}
	return !allDigits(labels[len(labels)-1])
}

// validLabel is [a-z0-9] [ *61[a-z0-9-] [a-z0-9] ].
func validLabel(l string) bool {
	if len(l) < 1 || len(l) > maxLabelLen || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '-' {
			return false
		}
	}
	return true
}

// validAttachPath is *( "/" segment ), segment = 1*[A-Za-z0-9._-], not "."
// or "..".
func validAttachPath(p string) bool {
	if p == "" {
		return true
	}
	if p[0] != '/' {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			if !pathByte(seg[i]) {
				return false
			}
		}
	}
	return true
}

func pathByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '-'
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
