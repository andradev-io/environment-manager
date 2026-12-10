package admin

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

type qrCase struct {
	name string
	data string
}

// qrRoundTripCases covers every version 1-10: random bytes and text at
// every length from 1 to 213 (so both sides of each capacity boundary),
// and otpauth URIs like admin init's with 32-character base32 secrets,
// short and long hostnames, and URIs sized to land on each boundary.
func qrRoundTripCases(t *testing.T) []qrCase {
	t.Helper()
	rng := rand.New(rand.NewSource(18004))
	const b32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	secret := func() string {
		var b strings.Builder
		for i := 0; i < 32; i++ {
			b.WriteByte(b32[rng.Intn(len(b32))])
		}
		return b.String()
	}
	host := func(n int) string {
		const chars = "abcdefghijklmnopqrstuvwxyz0123456789-"
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteByte(chars[rng.Intn(len(chars))])
		}
		return b.String()
	}
	var cases []qrCase
	for n := 1; n <= readerByteCapacityM[10]; n++ {
		raw := make([]byte, n)
		rng.Read(raw)
		cases = append(cases, qrCase{fmt.Sprintf("bytes-%d", n), string(raw)})
		cases = append(cases, qrCase{fmt.Sprintf("text-%d", n), strings.Repeat("envmgr ", n/7+1)[:n]})
	}
	for _, h := range []string{"envmgr", "DESKTOP-4F2K9QZ", "build-agent-07.ci.example.internal", host(63), host(100)} {
		cases = append(cases, qrCase{"otpauth-" + h, GenerateQRURI(h, secret())})
	}
	// URIs whose length is exactly at, and one past, each capacity.
	base := len(GenerateQRURI("", secret()))
	for v := 1; v <= 10; v++ {
		for _, n := range []int{readerByteCapacityM[v], readerByteCapacityM[v] + 1} {
			if n-base < 1 || n > readerByteCapacityM[10] {
				continue
			}
			uri := GenerateQRURI(host(n-base), secret())
			if len(uri) != n {
				t.Fatalf("built a %d-byte URI, want %d", len(uri), n)
			}
			cases = append(cases, qrCase{fmt.Sprintf("otpauth-len-%d", n), uri})
		}
	}
	return cases
}

func wantVersion(n int) int {
	for v := 1; v <= 10; v++ {
		if n <= readerByteCapacityM[v] {
			return v
		}
	}
	return 0
}

// TestQRRoundTrip encodes each case and reads it back with the independent
// reader, which checks every function pattern, both format copies (so the
// mask they name is the mask applied, or the Reed-Solomon check fails),
// the version blocks, every block's error correction and the padding.
func TestQRRoundTrip(t *testing.T) {
	cases := qrRoundTripCases(t)
	failed := 0
	perVersion := map[int][2]int{}
	for _, c := range cases {
		v := wantVersion(len(c.data))
		counts := perVersion[v]
		counts[1]++
		m, err := encodeQR(c.data)
		if err == nil {
			var res qrReadResult
			res, err = readQR(m)
			switch {
			case err != nil:
			case res.version != v:
				err = fmt.Errorf("version %d, want %d", res.version, v)
			case !bytes.Equal(res.text, []byte(c.data)):
				err = fmt.Errorf("read %q", res.text)
			}
		}
		if err != nil {
			failed++
			counts[0]++
			if failed <= 10 {
				t.Errorf("%s (%d bytes, version %d): %v", c.name, len(c.data), v, err)
			}
		}
		perVersion[v] = counts
	}
	for v := 1; v <= 10; v++ {
		t.Logf("version %2d: %d of %d failed", v, perVersion[v][0], perVersion[v][1])
	}
	if failed > 0 {
		t.Errorf("%d of %d inputs failed the round trip", failed, len(cases))
	} else {
		t.Logf("all %d inputs read back", len(cases))
	}
}

func TestQRTooLong(t *testing.T) {
	if _, err := encodeQR(strings.Repeat("a", readerByteCapacityM[10]+1)); err == nil {
		t.Fatal("expected an error for data over the version 10-M capacity")
	}
}

// TestFindVersionMatchesStandard checks findVersion against the byte-mode
// level M capacities of ISO/IEC 18004 Table 7 at every length.
func TestFindVersionMatchesStandard(t *testing.T) {
	for n := 1; n <= readerByteCapacityM[10]+1; n++ {
		if got, want := findVersion(n), wantVersion(n); got != want {
			t.Errorf("findVersion(%d) = %d, want %d", n, got, want)
		}
	}
}
