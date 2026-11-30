//go:build !windows

package install

import "testing"

func isElevatedProcess() bool { return false }

func checkAdminOnly(*testing.T, string) {}

func makeRemovable(*testing.T, string) {}
