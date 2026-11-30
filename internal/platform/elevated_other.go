//go:build !windows

package platform

// processElevated is a Windows notion; elsewhere Privilege.Root applies.
func processElevated() bool { return false }
