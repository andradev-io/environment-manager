package parent

import "golang.org/x/sys/windows"

// processAlive reports whether pid is a running process. os.Process.Signal
// only supports Kill on Windows, so Signal(0) cannot be used there; this
// opens the process and polls it instead.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}
