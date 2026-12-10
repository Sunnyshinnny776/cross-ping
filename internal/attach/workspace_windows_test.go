package attach

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Give the fixture workspace an inheritable read ACE like the one a host can
// place on its project. Check inheritance on the published leaf itself.
func TestWindowsWorkspaceCopyInheritsProjectACL(t *testing.T) {
	cwd := t.TempDir()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")(A;OICI;FR;;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(cwd, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	root, err := workspaceRoot(cwd)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	leaf, err := workspaceFile(root, "check.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := leaf.Close(); err != nil {
		t.Fatal(err)
	}
	saved, err := windows.GetNamedSecurityInfo(filepath.Join(cwd, "check.txt"), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err = saved.DACL()
	if err != nil || acl == nil {
		t.Fatalf("expected a file DACL: %v", err)
	}
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && ace.Header.AceFlags&windows.INHERITED_ACE != 0 &&
			(*windows.SID)(unsafe.Pointer(&ace.SidStart)).IsWellKnown(windows.WinBuiltinUsersSid) && ace.Mask&windows.FILE_READ_DATA != 0 {
			return
		}
	}
	t.Fatal("the project read permission was not inherited")
}

func TestWindowsWorkspaceRejectsJunctionInCwd(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/c", "mklink", "/J", "redirect", "target")
	cmd.Dir = base
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture junction: %v %s", err, out)
	}
	if f, err := workspaceRoot(filepath.Join(base, "redirect")); err == nil {
		f.Close()
		t.Fatal("opened redirected cwd")
	}
}
