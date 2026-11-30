package secrets

import (
	"fmt"
	"strconv"
	"strings"
)

type version [3]int

// minimumVersion is the first gopass with --nofuzzysearch and the documented
// exit codes.
var minimumVersion = version{1, 17, 0}

// MinimumVersion is the oldest gopass envmgr supports, such as "1.17.0", for
// messages.
func MinimumVersion() string { return minimumVersion.String() }

func (v version) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

func (v version) atLeast(other version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] > other[i]
		}
	}
	return true
}

// parseVersion reads the first line of `gopass --version`, such as
// "gopass 1.17.4 (commit) go1.24.0 linux amd64". A pre-release or build suffix
// ("1.18.0-rc1") is ignored.
func parseVersion(output string) (version, bool) {
	line, _, _ := strings.Cut(output, "\n")
	fields := strings.Fields(line)
	if len(fields) < 2 || fields[0] != "gopass" {
		return version{}, false
	}
	core, _, _ := strings.Cut(strings.TrimPrefix(fields[1], "v"), "-")
	core, _, _ = strings.Cut(core, "+")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var v version
	for i, part := range parts {
		n, ok := parseNumber(part)
		if !ok {
			return version{}, false
		}
		v[i] = n
	}
	return v, true
}

func parseNumber(s string) (int, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}
