//go:build windows

package claudesub

import (
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestConfigDirUnderProtectedHomeIsNotReadableByOtherUsers(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := auth.ProtectHomeDir(home); err != nil {
		t.Fatalf("protect home: %v", err)
	}
	if err := auth.CheckHomeDir(home); err != nil {
		t.Fatalf("home access: %v", err)
	}
	dir := filepath.Join(home, "claudesub", "account")
	if err := EnsureConfigDir(dir); err != nil {
		t.Fatalf("EnsureConfigDir: %v", err)
	}
	if foreign := foreignGrants(dirSDDL(t, home), dirSDDL(t, dir)); len(foreign) != 0 {
		t.Fatalf("config directory access differs from the protected home: %q", foreign)
	}
}

func TestBrowserCaptureUnderSharedTempIsNotReadableByOtherUsers(t *testing.T) {
	scratch := t.TempDir()
	grantEveryoneAccess(t, scratch)
	if err := auth.CheckHomeDir(scratch); err == nil {
		t.Fatal("a temp folder granted to everyone passed the private folder check")
	}
	t.Setenv("TMP", scratch)
	t.Setenv("TEMP", scratch)
	locate := func() (string, error) { return `C:\installed\dal.exe`, nil }
	c, err := prepareBrowserCapture("windows", locate, LoginMethodBrowser, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.close() })
	if err := auth.CheckHomeDir(c.dir); err != nil {
		t.Fatalf("capture folder access: %v", err)
	}
	dirSDDLText := dirSDDL(t, c.dir)
	for _, name := range []string{captureSinkName, captureNonceName} {
		if foreign := foreignGrants(dirSDDLText, dirSDDL(t, filepath.Join(c.dir, name))); len(foreign) != 0 {
			t.Fatalf("%s grants other principals: %q", name, foreign)
		}
	}
}

func dirSDDL(t *testing.T, dir string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("security info: %v", err)
	}
	return sd.String()
}

func grantEveryoneAccess(t *testing.T, path string) {
	t.Helper()
	sd, sdErr := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if sdErr != nil {
		t.Fatalf("security info: %v", sdErr)
	}
	dacl, _, daclErr := sd.DACL()
	if daclErr != nil {
		t.Fatalf("DACL: %v", daclErr)
	}
	everyone, sidErr := windows.StringToSid("S-1-1-0")
	if sidErr != nil {
		t.Fatalf("everyone sid: %v", sidErr)
	}
	var pinner runtime.Pinner
	pinner.Pin(everyone)
	defer pinner.Unpin()
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}
	merged, aclErr := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, dacl)
	if aclErr != nil {
		t.Fatalf("merge acl: %v", aclErr)
	}
	if applyErr := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil); applyErr != nil {
		t.Fatalf("grant everyone: %v", applyErr)
	}
}
