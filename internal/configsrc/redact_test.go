package configsrc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const testKey = "cfs_S3cr3t/Key+With=Specials&x"

// fetchWithBody answers every request with status and body and returns the
// error Fetch gives for key.
func fetchWithBody(t *testing.T, status int, body, key string) error {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	defer s.Close()
	_, err := (&Client{}).Fetch(context.Background(), s.URL, "a", "b", key)
	if err == nil {
		t.Fatalf("HTTP %d accepted", status)
	}
	return err
}

// noKey fails when msg shows key or any 8-rune piece of it.
func noKey(t *testing.T, msg, key string) {
	t.Helper()
	low := strings.ToLower(msg)
	for i := 0; i+8 <= len(key); i++ {
		if strings.Contains(low, strings.ToLower(key[i:i+8])) {
			t.Fatalf("a piece of the key (%q) is in %q", key[i:i+8], msg)
		}
	}
	if leaksKey(msg, key) {
		t.Fatalf("the key (encoded) is in %q", msg)
	}
}

func TestFetchRedactsEchoedKey(t *testing.T) {
	cases := map[string]string{
		"raw json":       `{"error":"invalid key ` + testKey + `"}`,
		"json slash":     `{"error":"invalid key ` + strings.ReplaceAll(testKey, "/", `\/`) + `"}`,
		"json unicode":   `{"error":"invalid key cfs_S3cr3t/Key+With=Specials&x"}`,
		"query escaped":  "invalid key " + url.QueryEscape(testKey),
		"lower percent":  "invalid key " + strings.ToLower(url.QueryEscape(testKey)),
		"path escaped":   "invalid key " + url.PathEscape(testKey),
		"control split":  "invalid key " + testKey[:6] + "\x1b[0m​" + testKey[6:],
		"newline split":  "invalid key " + testKey[:10] + "\r\n" + testKey[10:],
		"at the cut":     strings.Repeat("x", 190) + " " + testKey,
		"prefix only":    "invalid key " + testKey[:12] + "...",
		"twice and case": strings.ToUpper(testKey) + " " + testKey,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			msg := fetchWithBody(t, http.StatusBadRequest, body, testKey).Error()
			t.Logf("%s", msg)
			noKey(t, msg, testKey)
			if !strings.Contains(msg, "HTTP 400") {
				t.Fatalf("status lost: %q", msg)
			}
		})
	}
}

func TestFetchRedactionKeepsTheRestReadable(t *testing.T) {
	msg := fetchWithBody(t, http.StatusBadRequest, `{"error":"invalid key `+testKey+`"}`, testKey).Error()
	if !strings.Contains(msg, `invalid key `+Redacted) {
		t.Fatalf("redaction marker missing: %q", msg)
	}
}

// A short or empty key is never replaced inside text (it would match
// ordinary words); a body that shows it is withheld whole.
func TestFetchShortAndEmptyKeys(t *testing.T) {
	if msg := fetchWithBody(t, http.StatusBadRequest, "bad request: missing field", "").Error(); !strings.Contains(msg, "bad request: missing field") {
		t.Fatalf("empty key mangled the message: %q", msg)
	}
	if msg := fetchWithBody(t, http.StatusBadRequest, "bad request: missing field", "zq7").Error(); !strings.Contains(msg, "bad request: missing field") {
		t.Fatalf("short key mangled the message: %q", msg)
	}
	msg := fetchWithBody(t, http.StatusBadRequest, "invalid key zq7", "zq7").Error()
	if strings.Contains(msg, "zq7") || !strings.Contains(msg, withheldBody) || !strings.Contains(msg, "HTTP 400") {
		t.Fatalf("short key not withheld: %q", msg)
	}
}

// Names the server sends back as skipped reach a warning.
func TestFetchRedactsSkippedNames(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "OK=1\nbad-"+testKey+"=1\n")
	}))
	defer s.Close()
	res, err := (&Client{}).Fetch(context.Background(), s.URL, "a", "b", testKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 1 {
		t.Fatalf("skipped = %q", res.Skipped)
	}
	noKey(t, res.Skipped[0], testKey)
}

// A client that follows redirects puts the redirect URL in its error.
func TestFetchRedactsTransportErrors(t *testing.T) {
	dead := "ftp://127.0.0.1:1"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dead+"/x?token="+url.QueryEscape(r.Header.Get("X-Api-Key")), http.StatusFound)
	}))
	defer s.Close()
	_, ferr := (&Client{HTTP: &http.Client{}}).Fetch(context.Background(), s.URL, "a", "b", testKey)
	if ferr == nil {
		t.Fatal("no error")
	}
	t.Logf("%s", ferr)
	noKey(t, ferr.Error(), testKey)
	var un *Unavailable
	if !errors.As(ferr, &un) {
		t.Fatalf("not Unavailable: %T", ferr)
	}
	noKey(t, un.Error(), testKey)
}

func TestRedactErrShortKeyKeepsOwnText(t *testing.T) {
	e := errors.New(`Get "http://h/config/ab/cd?format=env": dial tcp: refused`)
	if got := redactErr(e, "ab", "http://h/config/ab/cd?format=env", "withheld"); got.Error() != e.Error() {
		t.Fatalf("own text hidden: %q", got)
	}
	if got := redactErr(errors.New("x ab"), "ab", "", "withheld"); got.Error() != "withheld" {
		t.Fatalf("short key shown: %q", got)
	}
}
