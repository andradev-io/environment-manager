//go:build !windows

package platform

import "errors"

var errWindowsOnly = errors.New("drive types and file permissions are read on Windows only")

// FileSecurity is read on Windows only.
func (osProbe) FileSecurity(string) (FileSecurity, error) { return FileSecurity{}, errWindowsOnly }

// Drive is HostDrive.
func (osProbe) Drive(letter byte) (DriveInfo, error) { return HostDrive(letter) }

// HostDrive describes a Windows drive letter; outside Windows it always
// fails.
func HostDrive(byte) (DriveInfo, error) { return DriveInfo{}, errWindowsOnly }
