package exitcode

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

func TestOrdinaryErrorPrintsAsBeforeAndExits1(t *testing.T) {
	var b bytes.Buffer
	got := Report(&b, errors.New("profile \"x\" not found"))
	if got != 1 {
		t.Fatalf("code = %d, want 1", got)
	}
	// main.go printed fmt.Fprintln(os.Stderr, err) before this package.
	if b.String() != "profile \"x\" not found\n" {
		t.Fatalf("printed %q", b.String())
	}
}

func TestNilIsZero(t *testing.T) {
	var b bytes.Buffer
	if got := Report(&b, nil); got != 0 || b.Len() != 0 {
		t.Fatalf("code %d, printed %q", got, b.String())
	}
}

func TestTypedErrorWithoutErrPrintsNothing(t *testing.T) {
	for _, code := range []int{OK, Failed, Refused, NeedsPerson, Interrupted} {
		var b bytes.Buffer
		if got := Report(&b, New(code, nil)); got != code {
			t.Fatalf("code = %d, want %d", got, code)
		}
		if b.Len() != 0 {
			t.Fatalf("printed %q for a typed error without Err", b.String())
		}
	}
}

func TestTypedErrorWithErrPrintsIt(t *testing.T) {
	var b bytes.Buffer
	if got := Report(&b, New(Refused, errors.New("no terminal"))); got != Refused {
		t.Fatalf("code = %d", got)
	}
	if b.String() != "no terminal\n" {
		t.Fatalf("printed %q", b.String())
	}
}

func TestWrappedTypedErrorIsFound(t *testing.T) {
	inner := New(NeedsPerson, errors.New("needs you"))
	err := fmt.Errorf("setup: %w", inner)
	var b bytes.Buffer
	if got := Report(&b, err); got != NeedsPerson {
		t.Fatalf("code = %d", got)
	}
	if b.String() != "setup: needs you\n" {
		t.Fatalf("printed %q", b.String())
	}
	if !errors.Is(err, inner.Err) {
		t.Fatal("Unwrap does not reach Err")
	}
	if got := Report(&bytes.Buffer{}, fmt.Errorf("x: %w", New(Interrupted, nil))); got != Interrupted {
		t.Fatalf("wrapped nil-Err code = %d", got)
	}
}

func TestOutOfRangeCodeIsFailed(t *testing.T) {
	if got := Code(New(300, nil)); got != Failed {
		t.Fatalf("300 -> %d", got)
	}
	if got := Code(New(-1, nil)); got != Failed {
		t.Fatalf("-1 -> %d", got)
	}
}

func TestTypedNilErrorIsFailedAndPrinted(t *testing.T) {
	var nilErr *Error
	for _, err := range []error{nilErr, fmt.Errorf("wrapped: %w", nilErr)} {
		var b bytes.Buffer
		if got := Report(&b, err); got != Failed {
			t.Fatalf("Report(%v) = %d, want %d", err, got, Failed)
		}
		if b.Len() == 0 {
			t.Fatal("a typed-nil exit error printed nothing")
		}
		if got := Code(err); got != Failed {
			t.Fatalf("Code = %d", got)
		}
	}
	if nilErr.Error() == "" || nilErr.Unwrap() != nil {
		t.Fatalf("nil receiver: %q %v", nilErr.Error(), nilErr.Unwrap())
	}
}

func TestErrorText(t *testing.T) {
	if New(3, nil).Error() != "exit code 3" {
		t.Fatal(New(3, nil).Error())
	}
	if New(2, errors.New("bad")).Error() != "bad" {
		t.Fatal("text")
	}
}
