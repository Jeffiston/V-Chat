//go:build unix && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package discovery

import "syscall"

// reuseAddr lets several V-Chat instances on one machine share the discovery
// port, as net.ListenMulticastUDP does on Linux.
func reuseAddr(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
