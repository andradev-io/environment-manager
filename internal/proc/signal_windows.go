package proc

import "os"

// signaled: Windows has no signals; every ended process has an exit code.
func signaled(*os.ProcessState) (string, bool) { return "", false }
