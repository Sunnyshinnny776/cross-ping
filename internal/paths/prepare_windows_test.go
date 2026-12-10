package paths

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"golang.org/x/sys/windows"
)

func TestWindowsPrivateDirectory(t *testing.T) {
	e := testenv.New(t)
	// Start under an explicitly broad parent. It must not contribute an ACE
	// to the new home or the default ACL of files created within the state.
	broad := filepath.Join(e.Root, "broad")
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(broad)
	if err != nil {
		t.Fatal(err)
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(p, &sa); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(broad); err == nil {
		t.Fatal("accepted a world-accessible state directory")
	}
	home := filepath.Join(broad, "home")
	state := filepath.Join(home, "state")
	t.Setenv("CROSS_PING_HOME", home)
	t.Setenv("CROSS_PING_STATE_DIR", state)
	if err := Prepare(state); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(state, "receipt")
	if err := os.WriteFile(child, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{home, state, child} {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		owner, _, err := sd.Owner()
		if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
			t.Fatalf("owner mismatch for %s: %v", path, err)
		}
		acl, _, err := sd.DACL()
		if err != nil || acl == nil || acl.AceCount != 3 {
			t.Fatalf("unexpected DACL for %s: %v", path, sd.String())
		}
		for i := uint16(0); i < acl.AceCount; i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
				t.Fatal(err)
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
				!(sid.Equals(user.User.Sid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.IsWellKnown(windows.WinLocalSystemSid)) {
				t.Fatalf("unexpected grant for %s: %v", path, sd.String())
			}
		}
	}
	if err := Prepare(state); err != nil {
		t.Fatalf("reopen: %v", err)
	}
}

func TestWindowsDirectoryACLRefusals(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	for _, sddl := range []string{
		"O:WDD:P(A;OICI;FA;;;" + sid + ")",
		"O:" + sid + "D:NO_ACCESS_CONTROL",
		"O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FR;;;BU)",
		"O:" + sid + "D:P(A;;FA;;;" + sid + ")",
	} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkACL(sd, "state", user.User.Sid, true); err == nil {
			t.Fatalf("accepted %s", sddl)
		}
	}
}

func TestWindowsDirectoryJunction(t *testing.T) {
	e := testenv.New(t)
	if err := os.Mkdir(filepath.Join(e.Root, "target"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/c", "mklink", "/J", "junction", "target")
	cmd.Dir = e.Root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v (%s)", err, out)
	}
	for _, path := range []string{"junction", filepath.Join("junction", "child")} {
		if err := Prepare(filepath.Join(e.Root, path)); err == nil || !strings.Contains(err.Error(), "isn't a regular directory") {
			t.Fatalf("Prepare(%s) = %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(e.Root, "target", "child")); !os.IsNotExist(err) {
		t.Fatalf("junction target was modified: %v", err)
	}
}
