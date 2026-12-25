package remote

import (
	"fmt"
	"net/netip"
	"strings"
)

// ParseWebProxies reads the values of `parent serve --web-behind-proxy`: IP
// addresses or CIDR ranges the reverse proxy connects from. Names are refused
// (a DNS answer must not decide who is trusted), and so is a range that holds
// every address.
func ParseWebProxies(values []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, v := range values {
		v = strings.TrimSpace(v)
		p, err := netip.ParsePrefix(v)
		if err != nil {
			a, aerr := netip.ParseAddr(v)
			if aerr != nil || a.Zone() != "" {
				return nil, fmt.Errorf("%q is not an IP address or a range such as 10.0.0.0/24", v)
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("%q: write an IPv4 range in its IPv4 form", v)
		}
		if p.Bits() == 0 || p.Addr().IsUnspecified() {
			return nil, fmt.Errorf("%q would trust every address; name the proxy's own", v)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
