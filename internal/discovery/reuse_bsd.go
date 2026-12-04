//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package discovery

import "syscall"

// reuseAddr lets several V-Chat instances on one machine share the discovery
// port, as net.ListenMulticastUDP does on BSD and macOS.
func reuseAddr(fd uintptr) error {
	if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
		return err
	}
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEPORT, 1)
}
