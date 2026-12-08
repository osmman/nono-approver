//go:build darwin

package webhook

import (
	"net"
	"syscall"
	"unsafe"
)

// peerPID returns the PID of the process on the other end of a connected
// unix socket. XNU exposes it as a SOL_LOCAL option (2, with 3 as an
// equivalent variant); older SDK headers do not name it. Returns 0 when the
// PID cannot be determined.
func peerPID(conn net.Conn) int {
	type syscallConn interface {
		SyscallConn() (syscall.RawConn, error)
	}
	raw, err := conn.(syscallConn).SyscallConn()
	if err != nil {
		return 0
	}
	var pid int32
	err = raw.Control(func(fd uintptr) {
		for _, option := range []uintptr{2, 3} {
			size := uint32(unsafe.Sizeof(pid))
			_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd,
				0 /* SOL_LOCAL */, option,
				uintptr(unsafe.Pointer(&pid)), uintptr(unsafe.Pointer(&size)), 0)
			if errno == 0 && pid > 0 {
				return
			}
			pid = 0
		}
	})
	if err != nil || pid <= 0 {
		return 0
	}
	return int(pid)
}
