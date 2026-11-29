package configsrc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// hostileBody tries to move the cursor, retitle the terminal, colour the
// output, reverse the text direction and forge an envmgr line.
const hostileBody = "teapot\x1b]0;owned\x07\x1b[2K\x1b[31mred\x1b[0m\r\nenvmgr: activated profile \"prod\" (machine-wide selection)\n‮gnp.exe​\x00\x9b31m tail"

// The body of an unexpected answer reaches stderr (through every caller):
// it must arrive without terminal controls, format characters or line
// breaks, and capped.
func TestFetchErrorBodyIsSanitised(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		fmt.Fprint(w, hostileBody)
	}))
	defer s.Close()
	_, err := (&Client{}).Fetch(context.Background(), s.URL, "a", "b", "k")
	if err == nil {
		t.Fatal("418 accepted")
	}
	msg := err.Error()
	t.Logf("%q", msg)
	for _, r := range msg {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			t.Fatalf("control or format character %U in %q", r, msg)
		}
	}
	for _, bad := range []string{"owned", "[31m", "[2K", "\n"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("%q survived in %q", bad, msg)
		}
	}
	if !strings.Contains(msg, "HTTP 418") || !strings.Contains(msg, "teapot") || !strings.Contains(msg, "red") {
		t.Fatalf("the readable part is gone: %q", msg)
	}
}

func TestSnippetCapsLengthOnRuneBoundaries(t *testing.T) {
	got := snippet([]byte(strings.Repeat("é", 500)))
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > 203 || !strings.HasSuffix(got, "...") {
		t.Fatalf("snippet = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if got := snippet([]byte("  a\tb\r\n\r\nc  ")); got != "a b c" {
		t.Fatalf("whitespace: %q", got)
	}
	if got := snippet([]byte("\xff\xfe bad utf8")); !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 kept: %q", got)
	}
}

// A refused connection reads the same on every OS (Windows and Linux word
// it differently) and stays Unavailable (the cache may answer).
func TestFetchRefusedConnectionIsTheSameEverywhere(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := "http://" + ln.Addr().String()
	ln.Close()
	_, err = (&Client{}).Fetch(context.Background(), server, "a", "b", "k")
	var un *Unavailable
	if !errors.As(err, &un) {
		t.Fatalf("err = %v, want Unavailable", err)
	}
	if want := "config server " + server + " refused the connection (is it running?)"; err.Error() != want {
		t.Fatalf("err = %q\nwant  %q", err, want)
	}
}

// A deadline also reads the same everywhere and keeps the context error.
func TestFetchDeadlineIsWordedAndWrapped(t *testing.T) {
	stop := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer s.Close()
	defer close(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 200e6)
	defer cancel()
	_, err := (&Client{}).Fetch(ctx, s.URL, "a", "b", "k")
	var un *Unavailable
	if !errors.As(err, &un) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if want := "config server " + s.URL + " did not answer in time"; err.Error() != want {
		t.Fatalf("err = %q, want %q", err, want)
	}
}
