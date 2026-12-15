//go:build windows

package fileinfo

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// setDACL gives path the access list in sddl, protected from inheritance.
func setDACL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// #147: the groups every account on the machine belongs to, when an access
// list lets them at a file's contents.
func TestBroadAccess(t *testing.T) {
	dir := t.TempDir()
	file := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// What WSL 3.0.2 creates: owner-only, protected.
	p := file("owner.vhdx")
	setDACL(t, p, "D:P(A;;FA;;;OW)(A;;FA;;;BA)")
	if g, protected, err := BroadAccess(p); err != nil || len(g) != 0 || !protected {
		t.Fatalf("owner-only: %v %v %v", g, protected, err)
	}

	// A drive root's kind of list: Users may read, Authenticated Users modify.
	p = file("shared.vhdx")
	setDACL(t, p, "D:P(A;;FA;;;OW)(A;;FR;;;BU)(A;;0x1301bf;;;AU)")
	if g, _, err := BroadAccess(p); err != nil || !slices.Equal(g, []string{"Users", "Authenticated Users"}) {
		t.Fatalf("shared: %v %v", g, err)
	}

	// Everyone with only the right to read attributes cannot reach the data.
	p = file("attrs.vhdx")
	setDACL(t, p, "D:P(A;;FA;;;OW)(A;;0x80;;;WD)")
	if g, _, err := BroadAccess(p); err != nil || len(g) != 0 {
		t.Fatalf("attributes only: %v %v", g, err)
	}

	// A file inherits its folder's list: private here, and reported as
	// inherited. (The test's own temp folder may well be shared, as one
	// under C:\msys64\tmp is, so the folder gets a list of its own.)
	private := filepath.Join(dir, "private")
	if err := os.Mkdir(private, 0o700); err != nil {
		t.Fatal(err)
	}
	setDACL(t, private, "D:P(A;OICI;FA;;;OW)(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)")
	p = filepath.Join(private, "inherited.vhdx")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if g, protected, err := BroadAccess(p); err != nil || len(g) != 0 || protected {
		t.Fatalf("inherited: %v %v %v", g, protected, err)
	}

	// The same folder opened to Users: the file inherits that too.
	shared := filepath.Join(dir, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	setDACL(t, shared, "D:P(A;OICI;FA;;;OW)(A;OICI;FR;;;BU)")
	p = filepath.Join(shared, "inherited.vhdx")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if g, protected, err := BroadAccess(p); err != nil || !slices.Equal(g, []string{"Users"}) || protected {
		t.Fatalf("inherited from a shared folder: %v %v %v", g, protected, err)
	}
}
