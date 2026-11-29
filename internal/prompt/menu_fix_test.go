package prompt

import (
	"context"
	"testing"
)

func TestPrintableEscapesLineAndParagraphSeparators(t *testing.T) {
	in := "a\u2028b\u2029c"
	if got, want := Printable(in), `a\u2028b\u2029c`; got != want {
		t.Fatalf("Printable(%q) = %q, want %q", in, got, want)
	}
	if !hasUnprintable("x\u2028") {
		t.Fatal("U+2028 counts as printable")
	}
}

func TestMenuRejectsQuitWordsAsKeys(t *testing.T) {
	for _, key := range []string{"quit", "QUIT", " Quit ", "q", "Q"} {
		opts := []Option{{Key: "a", Label: "A"}, {Key: key, Label: "the quit key"}}
		p, _ := scripted(t, key+"\n")
		if _, err := p.Choose(context.Background(), "pick", opts); err == nil || err == ErrQuit {
			t.Errorf("Choose with key %q: err %v, want a menu error", key, err)
		}
		p, _ = scripted(t, key+"\n")
		if _, err := p.ChooseMany(context.Background(), "pick", opts); err == nil || err == ErrQuit {
			t.Errorf("ChooseMany with key %q: err %v, want a menu error", key, err)
		}
	}
	p, _ := scripted(t, "quitter\n")
	if k, err := p.Choose(context.Background(), "pick", []Option{{Key: "quitter"}, {Key: "a"}}); err != nil || k != "quitter" {
		t.Fatalf("a key that only starts with quit is fine: %q %v", k, err)
	}
}
