package admin

import (
	"bytes"
	"strings"
	"testing"
)

// TestFormatInfoAnnexC checks the BCH format words against ISO/IEC 18004
// Annex C, Table C.1, for level M (all masks) and one level L word.
func TestFormatInfoAnnexC(t *testing.T) {
	for mask := 0; mask < 8; mask++ {
		if got, want := formatInfo(0b00, mask), readerFormatWordsM[mask]; got != want {
			t.Errorf("formatInfo(M, %d) = %015b, want %015b", mask, got, want)
		}
	}
	if got := formatInfo(0b01, 0); got != 0x77C4 {
		t.Errorf("formatInfo(L, 0) = %015b, want %015b", got, 0x77C4)
	}
}

// TestVersionInfoAnnexD checks the BCH version words against ISO/IEC 18004
// Annex D, Table D.1.
func TestVersionInfoAnnexD(t *testing.T) {
	for v := 7; v <= 10; v++ {
		if got, want := versionInfo(v), readerVersionWords[v]; got != want {
			t.Errorf("versionInfo(%d) = %018b, want %018b", v, got, want)
		}
	}
}

// TestRSKnownVector checks the Reed-Solomon encoder against the worked
// "HELLO WORLD" version 1-M example of the thonky.com QR tutorial: 16 data
// codewords and their 10 error correction codewords.
func TestRSKnownVector(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	if got := rsEncode(data, 10); !bytes.Equal(got, want) {
		t.Fatalf("rsEncode = %v, want %v", got, want)
	}
}

// TestQREveryMask forces each of the eight masks for one input per version
// and checks that the reader finds that mask in the format bits and reads
// the data back, so every mask pattern matches the standard's.
func TestQREveryMask(t *testing.T) {
	for v := 1; v <= 10; v++ {
		data := strings.Repeat("otpauth://totp/", 20)[:readerByteCapacityM[v]]
		for mask := 0; mask < 8; mask++ {
			m, err := encodeQRWithMask(data, mask)
			if err != nil {
				t.Fatalf("version %d mask %d: %v", v, mask, err)
			}
			res, err := readQR(m)
			if err != nil {
				t.Errorf("version %d mask %d: %v", v, mask, err)
				continue
			}
			if res.mask != mask || res.version != v || string(res.text) != data {
				t.Errorf("version %d mask %d: read version %d mask %d text ok=%v", v, mask, res.version, res.mask, string(res.text) == data)
			}
		}
	}
}

// TestQRChosenMask checks that encodeQR returns the symbol for the mask its
// format bits name, and that this mask has the lowest penalty.
func TestQRChosenMask(t *testing.T) {
	for _, data := range []string{
		"a",
		GenerateQRURI("envmgr", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"),
		GenerateQRURI("build-agent-07.ci.example.internal", "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"),
		strings.Repeat("x", 213),
	} {
		m, err := encodeQR(data)
		if err != nil {
			t.Fatal(err)
		}
		res, err := readQR(m)
		if err != nil {
			t.Fatalf("%d bytes: %v", len(data), err)
		}
		best, bestScore := -1, 0
		for mask := 0; mask < 8; mask++ {
			fixed, err := encodeQRWithMask(data, mask)
			if err != nil {
				t.Fatal(err)
			}
			if mask == res.mask && !equalMatrix(fixed, m) {
				t.Errorf("%d bytes: encodeQR differs from the mask %d symbol its format names", len(data), mask)
			}
			if s := penaltyScore(fixed, len(fixed)); best < 0 || s < bestScore {
				best, bestScore = mask, s
			}
		}
		if best != res.mask {
			t.Errorf("%d bytes: chose mask %d, lowest penalty is mask %d", len(data), res.mask, best)
		}
	}
}

// TestReaderRejectsWrongFormat shows the reader catches the old fault:
// format bits naming a mask other than the one applied.
func TestReaderRejectsWrongFormat(t *testing.T) {
	data := GenerateQRURI("envmgr", "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP")
	for mask := 0; mask < 8; mask++ {
		m, err := encodeQRWithMask(data, mask)
		if err != nil {
			t.Fatal(err)
		}
		writeFormatBits(m, len(m), (mask+1)%8)
		if _, err := readQR(m); err == nil {
			t.Errorf("mask %d with format naming mask %d: reader accepted it", mask, (mask+1)%8)
		}
	}
	m, _ := encodeQR(data)
	m[len(m)-8][8] = false
	if _, err := readQR(m); err == nil {
		t.Error("reader accepted a light dark module")
	}
}

func equalMatrix(a, b [][]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for j := range a[i] {
			if a[i][j] != b[i][j] {
				return false
			}
		}
	}
	return true
}
