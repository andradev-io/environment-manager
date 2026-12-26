//go:build windows

package subshell

import (
	"os"

	"golang.org/x/sys/windows"
)

// parentProgram returns the full path of the program that started envmgr, ""
// when it cannot be read. Windows reuses process ids, so a "parent" younger
// than envmgr is another process and does not count.
func parentProgram() string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getppid()))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	parent, ok := started(h)
	self, okSelf := started(windows.CurrentProcess())
	if !ok || !okSelf || parent > self {
		return ""
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// started is the process's creation time.
func started(h windows.Handle) (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	return created.Nanoseconds(), true
}
