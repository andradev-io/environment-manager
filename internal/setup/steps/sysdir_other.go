//go:build !unix && !windows

package steps

import "os"

func systemDirectory() string { return "" }

// openNoBlock opens p for reading (readSmall checks the mode before and after).
func openNoBlock(p string) (*os.File, error) { return os.Open(p) }

func writableDir(dir string) (bool, string) { return true, "not checked on this system" }
