package socket

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSigningSocketIgnoresCallerHome(t *testing.T) {
	fake := t.TempDir()
	t.Setenv("HOME", fake)
	home, err := AccountHome()
	if err != nil || home == fake || !filepath.IsAbs(home) {
		t.Fatalf("account home = %q, error = %v", home, err)
	}
}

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

func TestReplacesSocketLeftByCrash(t *testing.T) {
	home, err := os.MkdirTemp("", "na")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	crashed, err := Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	crashed.SetUnlinkOnClose(false) // A crash leaves the socket file behind.
	crashed.Close()
	l, err := Listen(home)
	if errors.Is(err, syscall.EPERM) {
		t.Skip("cannot connect to Unix sockets in this sandbox")
	}
	if err != nil {
		t.Fatalf("stale socket blocked startup: %v", err)
	}
	l.Close()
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
