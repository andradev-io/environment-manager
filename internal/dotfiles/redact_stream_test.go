package dotfiles

import (
	"bytes"
	"strings"
	"testing"
)

// F2: the redacting writer catches a secret however git cuts its writes, and
// still passes progress and partial lines on at once.
func TestRedactWriterStreams(t *testing.T) {
	const secret = "StreamSecret10"
	src := "https://127.0.0.1:1/x.git?token=" + secret
	text := "Cloning into 'c'...\nfatal: unable to access '" + src + "/': Failed to connect\n" +
		"remote: " + strings.ToUpper(secret) + " and " + secret + ".git\n"
	for _, size := range []int{1, 2, 3, 5, 7, 13, len(text)} {
		var out bytes.Buffer
		w := newRedactWriter(&out, src)
		for i := 0; i < len(text); i += size {
			end := min(i+size, len(text))
			w.Write([]byte(text[i:end]))
			if strings.Contains(strings.ToLower(out.String()), strings.ToLower(secret)) {
				t.Fatalf("chunks of %d: the secret passed:\n%s", size, out.String())
			}
		}
		w.Close()
		got := out.String()
		if strings.Contains(strings.ToLower(got), strings.ToLower(secret)) || !strings.Contains(got, "token=***") || !strings.HasPrefix(got, "Cloning into 'c'...\nfatal: unable to access 'https://127.0.0.1:1/x.git?token=***/'") {
			t.Fatalf("chunks of %d:\n%s", size, got)
		}
	}

	// progress and a partial line are written right away
	var out bytes.Buffer
	w := newRedactWriter(&out, src)
	w.Write([]byte("Receiving objects:  10% (1/10)\r"))
	if out.String() != "Receiving objects:  10% (1/10)\r" {
		t.Fatalf("progress held back: %q", out.String())
	}
	w.Write([]byte("Enter passphrase: "))
	if !strings.HasSuffix(out.String(), "Enter passphrase: ") {
		t.Fatalf("a partial line held back: %q", out.String())
	}
	// a cut secret at the very end is not shown
	w.Write([]byte("x " + secret[:6]))
	w.Close()
	if strings.Contains(out.String(), secret[:6]) {
		t.Fatalf("the start of the secret shows: %q", out.String())
	}
}

func TestRedactionsCoverEachPart(t *testing.T) {
	cases := map[string][]string{
		"https://me:p%40ssWord1@h/x.git":   {"p%40ssWord1", "p@ssWord1"},
		"https://TokenTwo2@h/x.git":        {"TokenTwo2"},
		"https://h/x.git?a=Val3&Bare4#Fr5": {"Val3", "Bare4", "Fr5"},
		"git:PassSix6@h:me/repo.git":       {"PassSix6"},
		"ssh://git:PassSeven7@h/r.git":     {"PassSeven7"},
	}
	for src, secrets := range cases {
		var out bytes.Buffer
		w := newRedactWriter(&out, src)
		for _, s := range secrets {
			w.Write([]byte("[" + s + "]\n"))
		}
		w.Write([]byte(src + "\n"))
		w.Close()
		for _, s := range secrets {
			if strings.Contains(out.String(), s) {
				t.Errorf("%s: %s shows:\n%s", src, s, out.String())
			}
		}
	}
	// readable sources hide nothing
	var out bytes.Buffer
	w := newRedactWriter(&out, "git@github.com:me/repo.git", "https://github.com/me/repo.git", "ssh://git@h/r.git")
	w.Write([]byte("git@github.com:me/repo.git main https://github.com/me/repo.git\n"))
	w.Close()
	if out.String() != "git@github.com:me/repo.git main https://github.com/me/repo.git\n" {
		t.Errorf("readable sources changed: %q", out.String())
	}
}
