//go:build !darwin

package webhook

import "net"

func peerPID(net.Conn) int { return 0 }
