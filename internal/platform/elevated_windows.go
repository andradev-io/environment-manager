//go:build windows

package platform

import "golang.org/x/sys/windows"

// processElevated reports whether this process runs with an elevated token.
// It only queries the token of the current process.
func processElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
