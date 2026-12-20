//go:build windows

package opencodev2

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func setFileSDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationOwnerWindowsACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		t.Fatalf("无法读取当前用户 SID，%v", err)
	}
	sid := user.User.Sid.String()
	dir := t.TempDir()

	t.Run("accepts private user ACL", func(t *testing.T) {
		p := filepath.Join(dir, "private.json")
		if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		setFileSDDL(t, p, "D:P(A;;FA;;;"+sid+")(A;;FA;;;BA)")
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		owner, err := registrationOwner(f)
		if err != nil || owner != sid {
			t.Fatalf("受保护登记文件被拒绝，owner=%q，err=%v", owner, err)
		}
	})

	for name, sddl := range map[string]string{
		"Everyone":            "D:P(A;;FA;;;" + sid + ")(A;;FR;;;WD)",
		"Users":               "D:P(A;;FA;;;" + sid + ")(A;;FR;;;BU)",
		"Authenticated Users": "D:P(A;;FA;;;" + sid + ")(A;;FR;;;AU)",
	} {
		t.Run("rejects "+name, func(t *testing.T) {
			p := filepath.Join(dir, name+".json")
			if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			setFileSDDL(t, p, sddl)
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := registrationOwner(f); !errors.Is(err, errRegistration) {
				t.Fatalf("未拒绝含 %s 权限的登记文件，err=%v", name, err)
			}
		})
	}

	t.Run("rejects NULL DACL", func(t *testing.T) {
		p := filepath.Join(dir, "null-dacl.json")
		if err := os.WriteFile(p, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
			nil, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := registrationOwner(f); !errors.Is(err, errRegistration) {
			t.Fatalf("未拒绝 NULL DACL 登记文件，err=%v", err)
		}
	})
}
