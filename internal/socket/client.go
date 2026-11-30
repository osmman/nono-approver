package socket

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// PrivateTransport connects only to the account-owned review socket.
func PrivateTransport(home, name string) (*http.Transport, error) {
	if name != CommitSocket && name != PushSocket {
		return nil, errors.New("unknown review socket")
	}
	dir := filepath.Join(home, ".nono-approver")
	sockPath := filepath.Join(dir, name)
	if !filepath.IsAbs(home) {
		return nil, errors.New("expected absolute account home")
	}
	// Give an app that is just starting a moment to create its socket.
	for i := 0; i < 30; i++ {
		if _, err := os.Lstat(sockPath); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Lstat(sockPath); err != nil {
		return nil, errors.New("nono-approver is not running")
	}
	for _, entry := range []struct {
		path string
		mode os.FileMode
	}{{dir, os.ModeDir | 0700}, {sockPath, os.ModeSocket | 0600}} {
		info, err := os.Lstat(entry.path)
		if err != nil {
			return nil, err
		}
		if info.Mode() != entry.mode || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			return nil, errors.New("approval socket must be private and owned by the current user")
		}
	}
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
		DisableCompression:     true,
		MaxResponseHeaderBytes: 8192,
	}, nil
}
