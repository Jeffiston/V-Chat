//go:build windows

package discovery

import "syscall"

// reuseAddr lets several V-Chat instances on one machine share the discovery
// port, as net.ListenMulticastUDP does on Windows.
func reuseAddr(fd uintptr) error {
	return syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
