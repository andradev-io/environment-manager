package configsrc

import (
	"math/rand"
	"net"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestValidAttachServerTable(t *testing.T) {
	long := func(n int) string { return "https://a.test/" + strings.Repeat("p", n-len("https://a.test/")) }
	label63 := strings.Repeat("a", 63)
	accept := []string{
		"https://config.example.com",
		"https://cfg.example.com:8443",
		"https://cfg.example.com/tenant/A_b-c.d",
		"https://xn--bcher-kva.example",
		"https://a",
		"https://a-b.c0",
		"https://1a.example",
		"https://10.0.0.5",
		"https://0.0.0.0",
		"https://255.255.255.255:65535",
		"https://[::1]",
		"https://[::1]:8443/x",
		"http://127.0.0.1",
		"http://127.255.0.9:8080",
		"http://127.0.0.1:1/api/v1",
		"http://[::1]",
		"http://[::1]:7000",
		"https://" + label63 + ".test",
		long(256),
	}
	for _, s := range accept {
		if err := ValidAttachServer(s); err != nil {
			t.Errorf("ValidAttachServer(%q) = %v, want nil", s, err)
		}
	}
	refuse := map[string]error{
		"":                              errAttachScheme,
		"config.example.com":            errAttachScheme,
		"HTTPS://a.test":                errAttachScheme,
		"Https://a.test":                errAttachScheme,
		"ftp://a.test":                  errAttachScheme,
		"https:/a.test":                 errAttachScheme,
		long(257):                       errAttachLength,
		"https://Config.example.com":    errAttachHost,
		"https://a_b.test":              errAttachHost,
		"https://-a.test":               errAttachHost,
		"https://a-.test":               errAttachHost,
		"https://a..test":               errAttachHost,
		"https://a.test.":               errAttachHost,
		"https://.a.test":               errAttachHost,
		"https://" + label63 + "a.test": errAttachHost,
		"https://123":                   errAttachHost,
		"https://1.2.3":                 errAttachHost,
		"https://127.1":                 errAttachHost,
		"https://256.0.0.1":             errAttachHost,
		"https://0177.0.0.1":            errAttachHost,
		"https://01.2.3.4":              errAttachHost,
		"https://[::ffff:127.0.0.1]":    errAttachHost,
		"https://[0:0:0:0:0:0:0:1]":     errAttachHost,
		"https://[::2]":                 errAttachHost,
		"https://[::1":                  errAttachHost,
		"https://[::1]x":                errAttachHost,
		"https://":                      errAttachHost,
		"https:///x":                    errAttachHost,
		"https://user@a.test":           errAttachHost,
		"https://user:pw@a.test":        errAttachPort,
		"https://a.test$(touch x)":      errAttachHost,
		"https://a.test;id":             errAttachHost,
		"https://a.test&b":              errAttachHost,
		"https://a.test|b":              errAttachHost,
		"https://a.test`id`":            errAttachHost,
		"https://a.test?x=1":            errAttachHost,
		"https://a.test#f":              errAttachHost,
		"https://a.test\\x":             errAttachHost,
		"https://a.test x":              errAttachHost,
		"https://bücher.example":        errAttachHost,
		"https://a.test:":               errAttachPort,
		"https://a.test:0":              errAttachPort,
		"https://a.test:080":            errAttachPort,
		"https://a.test:65536":          errAttachPort,
		"https://a.test:123456":         errAttachPort,
		"https://a.test:8a":             errAttachPort,
		"https://a.test:1:2":            errAttachPort,
		"https://a.test/":               errAttachPath,
		"https://a.test//x":             errAttachPath,
		"https://a.test/x/":             errAttachPath,
		"https://a.test/./x":            errAttachPath,
		"https://a.test/x/..":           errAttachPath,
		"https://a.test/%2e%2e":         errAttachPath,
		"https://a.test/a%20b":          errAttachPath,
		"https://a.test/a?b":            errAttachPath,
		"https://a.test/a#b":            errAttachPath,
		"https://a.test/a$b":            errAttachPath,
		"https://a.test/a'b":            errAttachPath,
		"https://a.test/a\"b":           errAttachPath,
		"https://a.test/a~b":            errAttachPath,
		"https://a.test/a+b":            errAttachPath,
		"https://a.test/a=b":            errAttachPath,
		"https://a.test/a,b":            errAttachPath,
		"https://a.test/a@b":            errAttachPath,
		"https://a.test/a|b":            errAttachPath,
		"https://a.test/a\nb":           errAttachPath,
		"http://localhost":              errAttachHTTP,
		"http://cfg.localhost:8080":     errAttachHTTP,
		"http://a.test":                 errAttachHTTP,
		"http://10.0.0.1":               errAttachHTTP,
		"http://128.0.0.1":              errAttachHTTP,
		"http://0.0.0.0":                errAttachHTTP,
		"http://[::ffff:127.0.0.1]":     errAttachHost,
		"http://127.1":                  errAttachHost,
		"http://0177.0.0.1":             errAttachHost,
		"http://[0:0:0:0:0:0:0:1]":      errAttachHost,
	}
	for s, want := range refuse {
		if got := ValidAttachServer(s); got != want {
			t.Errorf("ValidAttachServer(%q) = %v, want %v", s, got, want)
		}
	}
}

// TestValidAttachServerErrorsNeverEchoTheInput pins that no error text holds
// a hostile input.
func TestValidAttachServerErrorsNeverEchoTheInput(t *testing.T) {
	marker := "zq9marker"
	for _, s := range []string{
		"https://" + marker + "$(x)", "ftp://" + marker, "https://a.test/" + marker + "%00",
		"http://" + marker + ".test", "https://a.test:" + marker, "https://" + strings.Repeat(marker, 40),
	} {
		err := ValidAttachServer(s)
		if err == nil {
			t.Fatalf("ValidAttachServer(%q) accepted", s)
		}
		if strings.Contains(err.Error(), marker) {
			t.Fatalf("error %q echoes the input", err)
		}
	}
}

// genAttachServer builds a random URL from the attach grammar.
func genAttachServer(r *rand.Rand) string {
	const lower = "abcdefghijklmnopqrstuvwxyz0123456789"
	const seg = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
	pick := func(set string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = set[r.Intn(len(set))]
		}
		return string(b)
	}
	label := func() string {
		if r.Intn(3) == 0 {
			return pick(lower, 1)
		}
		mid := pick(lower+"-", r.Intn(8))
		return pick(lower, 1) + mid + pick("abcdefghijklmnopqrstuvwxyz", 1)
	}
	var host string
	https := r.Intn(2) == 0
	switch {
	case !https && r.Intn(2) == 0:
		host = "[::1]"
	case !https:
		host = "127." + strconv.Itoa(r.Intn(256)) + "." + strconv.Itoa(r.Intn(256)) + "." + strconv.Itoa(r.Intn(256))
	case r.Intn(4) == 0:
		host = strconv.Itoa(r.Intn(256)) + "." + strconv.Itoa(r.Intn(256)) + "." + strconv.Itoa(r.Intn(256)) + "." + strconv.Itoa(r.Intn(256))
	default:
		n := 1 + r.Intn(4)
		parts := make([]string, n)
		for i := range parts {
			parts[i] = label()
		}
		// The last label is not all digits.
		parts[n-1] = pick("abcdefghijklmnopqrstuvwxyz", 1) + parts[n-1]
		host = strings.Join(parts, ".")
	}
	s := "http://"
	if https {
		s = "https://"
	}
	s += host
	if r.Intn(2) == 0 {
		s += ":" + strconv.Itoa(1+r.Intn(65535))
	}
	for i := r.Intn(4); i > 0; i-- {
		sg := pick(seg, 1+r.Intn(10))
		if sg == "." || sg == ".." {
			sg = "x"
		}
		s += "/" + sg
	}
	return s
}

// TestValidAttachServerAcceptsTheGrammar: every URL built from the grammar
// is accepted.
func TestValidAttachServerAcceptsTheGrammar(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 20000; i++ {
		s := genAttachServer(r)
		if err := ValidAttachServer(s); err != nil {
			t.Fatalf("generated %q refused: %v", s, err)
		}
	}
}

// TestValidAttachServerProperties mutates grammar URLs with hostile bytes and
// checks every URL the rule accepts: only the allowed bytes, normalized form,
// no user info, query or fragment, at most 256 bytes, and plain http only to
// a loopback literal.
func TestValidAttachServerProperties(t *testing.T) {
	const hostile = " \t\r\n\x00\x7f'\"`$;&|<>()\\*?!{}#%@=+,~ABCZ:/[].-_é‮"
	r := rand.New(rand.NewSource(2))
	accepted := 0
	for i := 0; i < 50000; i++ {
		s := genAttachServer(r)
		for k := r.Intn(3); k >= 0; k-- {
			b := []byte(s)
			pos := r.Intn(len(b) + 1)
			ins := string([]rune(hostile)[r.Intn(len([]rune(hostile)))])
			switch r.Intn(3) {
			case 0: // insert
				s = string(b[:pos]) + ins + string(b[pos:])
			case 1: // replace
				if pos < len(b) {
					s = string(b[:pos]) + ins + string(b[pos+1:])
				}
			default: // delete
				if pos < len(b) {
					s = string(b[:pos]) + string(b[pos+1:])
				}
			}
		}
		if ValidAttachServer(s) != nil {
			continue
		}
		accepted++
		checkAttachProperties(t, s)
	}
	if accepted == 0 {
		t.Fatal("no mutated URL was accepted; the test checks nothing")
	}
}

func checkAttachProperties(t *testing.T, s string) {
	t.Helper()
	if len(s) > 256 {
		t.Fatalf("accepted %q: longer than 256 bytes", s)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte(".-_:/[]", c) >= 0
		if !ok {
			t.Fatalf("accepted %q: holds byte %q", s, c)
		}
	}
	norm, err := NormalizeServer(s)
	if err != nil || norm != s {
		t.Fatalf("accepted %q: NormalizeServer = %q, %v", s, norm, err)
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		t.Fatalf("accepted %q: parses as %+v, %v", s, u, err)
	}
	host := u.Hostname()
	if strings.ToLower(host) != host {
		t.Fatalf("accepted %q: upper-case host", s)
	}
	switch u.Scheme {
	case "https":
	case "http":
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() || (strings.Contains(host, ":") && host != "::1") {
			t.Fatalf("accepted %q: plain http to a non-loopback literal", s)
		}
	default:
		t.Fatalf("accepted %q: scheme %q", s, u.Scheme)
	}
}

func TestNormalizeServerRefusesPipe(t *testing.T) {
	for _, s := range []string{"https://a.test|b", "https://a.test/x|y", "|https://a.test", "http://localhost:80/a|b"} {
		_, err := NormalizeServer(s)
		if err == nil || err.Error() != "config server URL must not contain '|'" {
			t.Errorf("NormalizeServer(%q) = %v, want the '|' refusal", s, err)
		}
	}
	// A percent-encoded '|' stays encoded in the normalized form.
	if norm, err := NormalizeServer("https://a.test/x%7Cy"); err != nil || strings.Contains(norm, "|") {
		t.Errorf("NormalizeServer(%%7C) = %q, %v", norm, err)
	}
}

// TestValidDNSNameLength pins the 253-byte bound, which the 256-byte URL
// bound makes unreachable through ValidAttachServer.
func TestValidDNSNameLength(t *testing.T) {
	ok := strings.Repeat("a.", 125) + "abc" // 253 bytes
	if len(ok) != 253 || !validDNSName(ok) {
		t.Fatalf("253-byte name refused (len %d)", len(ok))
	}
	if validDNSName(ok + "d") {
		t.Fatal("254-byte name accepted")
	}
}
