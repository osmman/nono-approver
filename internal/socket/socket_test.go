package socket

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateListener(t *testing.T) {
	// macOS sun_path is short; use a short, private test directory.
	home, err := os.MkdirTemp("", "na")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	l, err := Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	path := filepath.Join(home, ".nono-approver", "approval.sock")
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&(os.ModeType|0777) != os.ModeSocket|0600 {
		t.Fatalf("socket: %v, %v", info, err)
	}
	if other, err := Listen(home); err == nil {
		other.Close()
		t.Fatal("second instance replaced the listener")
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("socket survived close: %v", err)
	}
}

func TestRejectUnsafeDirectory(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".nono-approver")
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	if l, err := Listen(home); err == nil {
		l.Close()
		t.Fatal("followed a symlink")
	}
}
