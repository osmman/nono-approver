// Package socket owns the app's private, host-side Unix listener.
package socket

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
)

// AccountHome selects the signing endpoint independently of the Git caller's HOME.
func AccountHome() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(u.HomeDir) {
		return "", fmt.Errorf("account has no absolute home directory")
	}
	return u.HomeDir, nil
}

// Listen refuses to start next to a running instance, but replaces a socket
// left behind by one that crashed.
func Listen(home string) (*net.UnixListener, error) {
	return listen(home, "approval.sock")
}

// Commit reviews use their own listener so each socket serves exactly one protocol.
const CommitSocket = "commit.sock"
const PushSocket = "push.sock"

func ListenPush(home string) (*net.UnixListener, error) {
	return listen(home, PushSocket)
}

func ListenCommit(home string) (*net.UnixListener, error) {
	return listen(home, CommitSocket)
}

func listen(home, name string) (*net.UnixListener, error) {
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
	path := filepath.Join(dir, name)
	if info, err := os.Lstat(path); err == nil && info.Mode().Type() == os.ModeSocket {
		conn, err := net.Dial("unix", path)
		if err == nil {
			conn.Close()
			return nil, fmt.Errorf("nono-approver is already running (%s)", path)
		}
		// Only "refused" proves nobody is listening.
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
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
