package install

import "unsafe"

// unsafePointer reads an ACE's SID in place (tests only).
func unsafePointer(p *uint32) unsafe.Pointer { return unsafe.Pointer(p) }
