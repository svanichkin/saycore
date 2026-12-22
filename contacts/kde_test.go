//go:build (linux && !android) || freebsd || netbsd

package contacts

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// KDE's books kept in the folder, by Akonadi's settings: the default path,
// one written with $HOME, another folder's left out.
func TestKDEBooks(t *testing.T) {
	home := t.TempDir()
	conf, dir, other := filepath.Join(home, "conf"), filepath.Join(home, ".local", "share", "contacts"), filepath.Join(home, "other")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", conf)
	t.Setenv("XDG_DATA_HOME", "")
	for _, d := range []string{filepath.Join(conf, "akonadi"), dir, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if ids := kdeBooks(dir); ids != nil {
		t.Fatalf("no KDE: %v", ids)
	}
	for path, text := range map[string]string{
		"akonadi/agentsrc":              "[Instances]\nakonadi_contacts_resource_0\\AgentType=akonadi_contacts_resource\nakonadi_contacts_resource_1\\AgentType=akonadi_contacts_resource\nakonadi_maildir_resource_0\\AgentType=akonadi_maildir_resource\nakonadi_contacts_resource_2\\AgentType=akonadi_contacts_resource\n",
		"akonadi_contacts_resource_1rc": "[General]\nPath=" + other + "\n",
		"akonadi_contacts_resource_2rc": "[General]\nPath[$e]=$HOME/.local/share/contacts/\n",
	} {
		if err := os.WriteFile(filepath.Join(conf, path), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if ids := kdeBooks(dir); len(ids) != 2 || ids[0] != "akonadi_contacts_resource_0" || ids[1] != "akonadi_contacts_resource_2" {
		t.Fatalf("its books: %v", ids)
	}
	if ids := kdeBooks(other); len(ids) != 1 || ids[0] != "akonadi_contacts_resource_1" {
		t.Fatalf("another folder's: %v", ids)
	}
}

// Akonadi itself (SAY_KDE=1, on a session's bus of the test's own, its
// contacts in the default folder): what it is told of is for the one who
// runs it to see.
func TestAkonadi(t *testing.T) {
	if os.Getenv("SAY_KDE") == "" {
		t.Skip("SAY_KDE: Akonadi to try it on")
	}
	if len(kdeBooks(DefaultFolder())) != 1 {
		t.Fatal("KDE's book not found")
	}
	s := NewStore(filepath.Join(t.TempDir(), "c.json"), "", "laptop", 7777, nil)
	uid, err := s.Update("", func(p *Person) { p.Given, p.Devices = "Ann", []Device{{Host: "201::1", Port: 7777}} })
	if err != nil {
		t.Fatal(err)
	}
	step := func(name string) {
		time.Sleep(3 * time.Second)
		if err := os.WriteFile(os.Getenv("SAY_KDE")+"/"+name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 100; i++ { // looked at
			if _, err := os.Stat(os.Getenv("SAY_KDE") + "/" + name); err != nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("nobody looks")
	}
	step("added")
	if _, err := s.Update(uid, func(p *Person) { p.Given = "Anna" }); err != nil {
		t.Fatal(err)
	}
	step("edited")
	if err := s.Remove(uid); err != nil {
		t.Fatal(err)
	}
	step("removed")
}
