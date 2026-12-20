//go:build windows

package localipc

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func isolatedEndpoint(t *testing.T) (func() (listener, error), func() (io.ReadWriteCloser, error)) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		t.Fatalf("无法读取当前用户 SID，%v", err)
	}
	prefix := `\\.\pipe\api-proxy-agent-flow-test-` + rand.Text() + "-"
	fullName, err := windows.UTF16PtrFromString(prefix + user.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	open := func() (listener, error) {
		return listenPipe(prefix)
	}
	dial := func() (io.ReadWriteCloser, error) {
		deadline := time.Now().Add(5 * time.Second)
		for {
			handle, err := windows.CreateFile(fullName, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
			if err == nil {
				return os.NewFile(uintptr(handle), "agent-flow-client"), nil
			}
			if !errors.Is(err, windows.ERROR_PIPE_BUSY) || time.Now().After(deadline) {
				return nil, err
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return open, dial
}

func TestPrivateDirWindowsACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		t.Fatalf("无法读取当前用户 SID，%v", err)
	}
	sid := user.User.Sid.String()
	nested := filepath.Join(t.TempDir(), "nested", "pending")
	if err := privateDir(nested); err != nil {
		t.Fatalf("自动创建多层私有目录失败，%v", err)
	}
	if err := privateDir(nested); err != nil {
		t.Fatalf("复用已建私有目录失败，%v", err)
	}
	for name, sddl := range map[string]string{
		"Everyone": "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FR;;;WD)",
		"Users":    "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FR;;;BU)",
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			sd, err := windows.SecurityDescriptorFromString(sddl)
			if err != nil {
				t.Fatal(err)
			}
			acl, _, err := sd.DACL()
			if err != nil {
				t.Fatal(err)
			}
			if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
				windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
				nil, nil, acl, nil); err != nil {
				t.Fatal(err)
			}
			if err := privateDir(dir); !errors.Is(err, errPeer) {
				t.Fatalf("未拒绝含 %s 权限的私有目录，err=%v", name, err)
			}
		})
	}
}
