package remote

import "testing"

func TestParseWebProxies(t *testing.T) {
	got, err := ParseWebProxies([]string{"10.0.0.7", " 10.1.2.3/24 ", "::1", "::ffff:10.0.0.8"})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"10.0.0.7/32", "10.1.2.0/24", "::1/128", "10.0.0.8/32"} {
		if got[i].String() != want {
			t.Errorf("%d: %s, want %s", i, got[i], want)
		}
	}
	for _, bad := range []string{"", "proxy.lan", "10.0.0.7:80", "0.0.0.0", "0.0.0.0/0", "::/0", "::", "fe80::1%eth0", "10.0.0.0/33", "::ffff:10.0.0.0/120"} {
		if p, err := ParseWebProxies([]string{bad}); err == nil {
			t.Errorf("%q was accepted as %v", bad, p)
		}
	}
}
