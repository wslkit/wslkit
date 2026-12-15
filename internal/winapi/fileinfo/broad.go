//go:build windows

package fileinfo

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// broadSIDs are the groups that take in every person who can sign in to the
// machine, by the name wslkit reports them under.
var broadSIDs = map[string]string{
	"S-1-1-0":      "Everyone",
	"S-1-5-11":     "Authenticated Users",
	"S-1-5-32-545": "Users",
}

// contentAccess is any right to a file's data: reading, writing or appending
// it, directly or through a generic right.
const contentAccess = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
	windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_ALL

// BroadAccess names the groups covering every signed-in user that path's
// access list lets at its contents, and says whether the list is protected
// from inheritance. A file with no access list at all gives everyone full
// access, and is reported as Everyone.
//
// WSL creates each distribution's disk with a protected list that lets in
// only the user and Administrators (microsoft/WSL#41678, 3.0.2). A disk that
// inherits its folder's list instead, as wsl --manage --move to another
// volume left it before 3.1.0 (microsoft/WSL#42487), is often readable by
// every account on the machine.
func BroadAccess(path string) (groups []string, protected bool, err error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, false, err
	}
	control, _, err := sd.Control()
	if err != nil {
		return nil, false, err
	}
	protected = control&windows.SE_DACL_PROTECTED != 0
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		// No DACL: everyone has full access.
		return []string{"Everyone"}, protected, nil
	}
	seen := map[string]bool{}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, protected, err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if uint32(ace.Mask)&contentAccess == 0 {
			continue
		}
		sid := (*windows.SID)(unsafeSIDStart(ace))
		if name, ok := broadSIDs[sid.String()]; ok && !seen[name] {
			seen[name] = true
			groups = append(groups, name)
		}
	}
	return groups, protected, nil
}

// unsafeSIDStart is the SID stored inline at the end of an ACE.
func unsafeSIDStart(ace *windows.ACCESS_ALLOWED_ACE) unsafe.Pointer {
	return unsafe.Pointer(&ace.SidStart)
}
