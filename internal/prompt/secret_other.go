//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package prompt

import (
	"errors"
	"fmt"
	"os"
)

var secretSignals = []os.Signal{os.Interrupt}

const hiddenLineLimit = 4095

func discardInput(*os.File) (int, error) { return 0, nil }

func canHide(*os.File) error {
	return fmt.Errorf("%w: hidden input is not supported on this system", ErrCannotHide)
}

func hideInput(*os.File) (func() error, error) {
	return nil, errors.New("hidden input is not supported on this system")
}
