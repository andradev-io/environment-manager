package tray

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// iconGolden are the SHA-256 sums of the icons IconFor drew before the
// attention variant existed (admin panel phase F), keyed by hasSelection and
// lightTaskbar: without attention, every variant must stay byte-identical.
var iconGolden = map[[2]bool]string{
	{false, false}: "60a8055e71e6c1c2ce6b1e2659f764cd022040d40610166bb1bdd03d60b2f5bc",
	{false, true}:  "755849655ac01f6c6902a47224860a375bc63b4e70ade681a4e4ce336c47bdfb",
	{true, false}:  "8e9cc6185a8be0f3d0e6a6c291f01019de1e7f4dfdc0ba058999e3216408f9ff",
	{true, true}:   "ec36cc2d096985da1cfcb7ae24550eeaae1db2e4394562bf3900212c9a3acf21",
}

func TestIconWithoutAttentionIsUnchanged(t *testing.T) {
	for k, want := range iconGolden {
		sum := sha256.Sum256(IconFor(k[0], k[1], false))
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("IconFor(%v, %v, false): sha256 %s want %s", k[0], k[1], got, want)
		}
	}
	// Icon is the dark-taskbar icon without attention.
	if !bytes.Equal(Icon(true), IconFor(true, false, false)) || !bytes.Equal(Icon(false), IconFor(false, false, false)) {
		t.Fatal("Icon is not IconFor(hasSelection, false, false)")
	}
}

// The attention variant draws an opaque accent dot in the top right corner,
// in a colour for each taskbar theme, and leaves the rest of the mark as it
// is: the strokes away from the dot and the transparent corners.
func TestIconAttentionVariant(t *testing.T) {
	type px struct{ x, y int }
	near := func(a, b byte) bool { d := int(a) - int(b); return d >= -6 && d <= 6 }
	for _, tc := range []struct {
		name          string
		active, light bool
		dot           [3]byte // r, g, b
	}{
		{"active dark", true, false, [3]byte{0xFF, 0x9F, 0x1C}},
		{"active light", true, true, [3]byte{0xC2, 0x41, 0x0C}},
		{"none dark", false, false, [3]byte{0xFF, 0x9F, 0x1C}},
		{"none light", false, true, [3]byte{0xC2, 0x41, 0x0C}},
	} {
		plain, att := IconFor(tc.active, tc.light, false), IconFor(tc.active, tc.light, true)
		if bytes.Equal(plain, att) {
			t.Fatalf("%s: the attention icon equals the plain one", tc.name)
		}
		if len(plain) != len(att) {
			t.Fatalf("%s: sizes differ (%d, %d)", tc.name, len(plain), len(att))
		}
		for _, size := range []int{16, 32} {
			sc := func(p px) px { return px{p.x * size / 32, p.y * size / 32} }
			// The dot's centre is the accent colour, opaque.
			c := sc(px{26, 6})
			b, g, r, a := pixel(t, att, size, c.x, c.y)
			if a != 255 || !near(r, tc.dot[0]) || !near(g, tc.dot[1]) || !near(b, tc.dot[2]) {
				t.Errorf("%s %dpx dot: got rgba(%d,%d,%d,%d) want %v", tc.name, size, r, g, b, a, tc.dot)
			}
			// In the plain icon the same pixel is not the accent colour.
			b, g, r, _ = pixel(t, plain, size, c.x, c.y)
			if near(r, tc.dot[0]) && near(g, tc.dot[1]) && near(b, tc.dot[2]) {
				t.Errorf("%s %dpx: the plain icon already has the dot colour", tc.name, size)
			}
			// Away from the dot every pixel is the plain icon's.
			for _, p := range []px{{6, 12}, {16, 10}, {16, 22}, {26, 22}, {0, 0}, {0, 31}, {31, 31}} {
				q := sc(p)
				pb, pg, pr, pa := pixel(t, plain, size, q.x, q.y)
				ab, ag, ar, aa := pixel(t, att, size, q.x, q.y)
				if pb != ab || pg != ag || pr != ar || pa != aa {
					t.Errorf("%s %dpx (%d,%d): the attention icon changed a pixel away from the dot", tc.name, size, q.x, q.y)
				}
			}
		}
	}
	if bytes.Equal(IconFor(true, false, true), IconFor(true, true, true)) {
		t.Fatal("the attention dot looks the same on both taskbar themes")
	}
}
