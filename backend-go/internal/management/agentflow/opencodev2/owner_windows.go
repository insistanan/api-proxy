package opencodev2

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isBroadWindowsSID(sid *windows.SID) bool {
	for _, group := range []windows.WELL_KNOWN_SID_TYPE{
		windows.WinWorldSid,
		windows.WinAuthenticatedUserSid,
		windows.WinBuiltinUsersSid,
		windows.WinBuiltinGuestsSid,
		windows.WinAnonymousSid,
		windows.WinInteractiveSid,
		windows.WinNetworkSid,
		windows.WinBuiltinPowerUsersSid,
	} {
		if sid.IsWellKnown(group) {
			return true
		}
	}
	return false
}

// 检查已打开的登记文件，避免按文件名重复查找时对象被替换。
func registrationOwner(file *os.File) (string, error) {
	defer runtime.KeepAlive(file)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return "", errRegistration
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", errRegistration
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return "", errRegistration
	}
	ownedByUser := owner.Equals(user.User.Sid)
	if !ownedByUser && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return "", errRegistration
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return "", errRegistration
	}
	hasCurrentUser := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return "", errRegistration
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return "", errRegistration
		}
		// ACCESS_ALLOWED_ACE 的 SidStart 是尾随变长 SID 的第一个 DWORD。
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(user.User.Sid) {
			hasCurrentUser = true
			continue
		}
		if isBroadWindowsSID(sid) {
			return "", errRegistration
		}
	}
	if !ownedByUser && !hasCurrentUser {
		return "", errRegistration
	}
	return user.User.Sid.String(), nil
}
