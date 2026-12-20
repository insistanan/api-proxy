package localipc

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 在创建时指定只允许当前用户的可继承权限，已有目录只检查，不替换用户 ACL。
func privateDir(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return errPeer
	}
	sid := user.User.Sid.String()
	if sid == "" {
		return errPeer
	}
	if parent := filepath.Dir(dir); parent != "" && parent != dir {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	var attrs windows.SecurityAttributes
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	attrs.SecurityDescriptor = sd
	if err := windows.CreateDirectory(path, &attrs); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errPeer
	}
	actual, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(actual)
	owner, _, err := actual.Owner()
	if err != nil || owner == nil || (!owner.Equals(user.User.Sid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
		return errPeer
	}
	acl, _, err := actual.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return errPeer
	}
	const inherit = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	hasUserInherit := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errPeer
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if aceSID.Equals(user.User.Sid) {
			if ace.Header.AceFlags&inherit == inherit {
				hasUserInherit = true
			}
			continue
		}
		if !aceSID.IsWellKnown(windows.WinLocalSystemSid) && !aceSID.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return errPeer
		}
	}
	if !hasUserInherit {
		return errPeer
	}
	return nil
}
