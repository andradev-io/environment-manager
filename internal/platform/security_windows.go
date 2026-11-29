//go:build windows

package platform

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FileSecurity reads the owner and DACL of the object at p from one handle
// opened for READ_CONTROL and FILE_READ_ATTRIBUTES only, with
// FILE_FLAG_OPEN_REPARSE_POINT (a link or junction is opened itself, never
// followed) and FILE_FLAG_BACKUP_SEMANTICS (needed to open a folder). It
// reads nothing else and changes nothing.
func (osProbe) FileSecurity(p string) (FileSecurity, error) { return readFileSecurity(p) }

// Drive is HostDrive.
func (osProbe) Drive(letter byte) (DriveInfo, error) { return HostDrive(letter) }

func readFileSecurity(p string) (FileSecurity, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return FileSecurity{}, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return FileSecurity{}, err
	}
	defer windows.CloseHandle(h)
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_DISK {
		return FileSecurity{}, fmt.Errorf("not a file on disk (type %d, %v)", t, err)
	}
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return FileSecurity{}, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return FileSecurity{}, err
	}
	s, err := describeDescriptor(sd)
	if err != nil {
		return FileSecurity{}, err
	}
	s.Dir = fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	s.Reparse = fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	return s, nil
}

// describeDescriptor turns a self-relative security descriptor (on the Go
// heap) into a FileSecurity. A malformed entry is an error.
func describeDescriptor(sd *windows.SECURITY_DESCRIPTOR) (FileSecurity, error) {
	var s FileSecurity
	owner, _, err := sd.Owner()
	if err != nil {
		return s, fmt.Errorf("owner: %w", err)
	}
	if owner != nil {
		if !owner.IsValid() {
			return s, errors.New("owner: not a valid SID")
		}
		s.Owner = owner.String()
	}
	dacl, _, err := sd.DACL()
	switch {
	case errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND):
		s.NullDACL = true // no DACL at all
		return s, nil
	case err != nil:
		return s, fmt.Errorf("access list: %w", err)
	case dacl == nil:
		s.NullDACL = true // a NULL DACL
		return s, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return s, fmt.Errorf("access entry %d: %w", i, err)
		}
		a := ACE{Type: ace.Header.AceType, Flags: ace.Header.AceFlags, Mask: uint32(ace.Mask)}
		if a.Type == AceAllowed || a.Type == AceDenied {
			// header (4) + mask (4) + a SID of at least 8 bytes
			const sidOffset = 8
			if ace.Header.AceSize < sidOffset+8 {
				return s, fmt.Errorf("access entry %d: too short", i)
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if !sid.IsValid() || sid.Len() > int(ace.Header.AceSize)-sidOffset {
				return s, fmt.Errorf("access entry %d: not a valid SID", i)
			}
			a.SID = sid.String()
		}
		s.ACEs = append(s.ACEs, a)
	}
	return s, nil
}

// HostDrive describes a drive letter of this machine without opening any
// file on the drive. It first reads the letter's DOS device target
// (QueryDosDevice, a lookup in the object manager's name space: no I/O to
// the drive), as this process sees it and system-wide. A target that names a
// network redirector, or a subst drive that leads to one or to a UNC path,
// is reported remote without asking further. Only then is GetDriveType
// asked for the root. GetDriveType is documented to answer from the device
// type; that it never contacts a share is not verified (for the known
// redirectors it is never called).
func HostDrive(letter byte) (DriveInfo, error) { return hostDrive(letter, 0) }

func hostDrive(letter byte, depth int) (DriveInfo, error) {
	if !isLetter(letter) {
		return DriveInfo{}, fmt.Errorf("%q is not a drive letter", letter)
	}
	name := string(rune(upper(letter))) + ":"
	dev, err := queryDosDevice(name)
	if err != nil {
		return DriveInfo{}, fmt.Errorf("%s: %w", name, err)
	}
	info := DriveInfo{Device: dev}
	if g, err := queryDosDevice(`Global\` + name); err == nil {
		info.Global = g
	}
	if remoteDevice(dev) {
		info.Type = DriveRemote
		return info, nil
	}
	if under, ok := substDrive(dev); ok {
		if depth >= 4 {
			return info, fmt.Errorf("%s: too many subst drives in a row", name)
		}
		u, err := hostDrive(under, depth+1)
		if err != nil {
			return info, fmt.Errorf("%s is a subst drive of %c:: %w", name, under, err)
		}
		if u.Remote() {
			info.Type = DriveRemote
			return info, nil
		}
	}
	root, err := windows.UTF16PtrFromString(name + `\`)
	if err != nil {
		return info, err
	}
	info.Type = DriveType(windows.GetDriveType(root))
	return info, nil
}

// queryDosDevice returns the first target of a DOS device name.
func queryDosDevice(name string) (string, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	for size := uint32(512); size <= 32768; size *= 2 {
		buf := make([]uint16, size)
		got, err := windows.QueryDosDevice(n, &buf[0], size)
		if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if err != nil {
			return "", err
		}
		if got == 0 {
			return "", errors.New("empty device name")
		}
		return windows.UTF16ToString(buf[:got]), nil // up to the first NUL
	}
	return "", errors.New("device name too long")
}
