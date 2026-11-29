//go:build !unix && !windows

package steps

func systemDirectory() string { return "" }

func writableDir(dir string) (bool, string) { return true, "not checked on this system" }
