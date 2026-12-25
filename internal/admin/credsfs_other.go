//go:build !unix && !windows

package admin

func linkNotSupported(error) bool { return false }
func renameRetryable(error) bool  { return false }
func sharingViolation(error) bool { return false }
func syncDir(string)              {}
