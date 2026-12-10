package contacts

import "testing"

// A folder fixed is the default and the only one; "" frees it again.
func TestFixFolder(t *testing.T) {
	defer FixFolder("")
	FixFolder("/app/Contacts")
	if !FolderFixed() || DefaultFolder() != "/app/Contacts" {
		t.Fatalf("fixed: %v %q", FolderFixed(), DefaultFolder())
	}
	FixFolder("")
	if FolderFixed() || DefaultFolder() == "/app/Contacts" {
		t.Fatalf("freed: %v %q", FolderFixed(), DefaultFolder())
	}
}
