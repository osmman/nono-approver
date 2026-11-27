// Package socket owns the app's private, host-side Unix listener.
package socket

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// Listen never unlinks an existing socket: it may belong to a running app.
func Listen(home string) (*net.UnixListener, error) {
	if !filepath.IsAbs(home) {
		return nil, fmt.Errorf("expected an absolute home directory")
	}
	dir := filepath.Join(home, ".nono-approver")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("%s must be a private directory owned by the current user (mode 0700)", dir)
	}
	path := filepath.Join(dir, "approval.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
