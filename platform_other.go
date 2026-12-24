//go:build !windows

package main

import (
	"errors"
	"net"
	"os"
	"runtime"
	"syscall"
)

// soReusePort is SO_REUSEPORT, which package syscall does not define on every
// Linux architecture (amd64 among them).
func soReusePort() int {
	if runtime.GOOS == "linux" {
		return 0xf
	}
	return 0x200 // macOS and the BSDs
}

// reuseListenConfig returns a config that sets SO_REUSEADDR and SO_REUSEPORT,
// so several gochat processes can share the discovery port, and SO_BROADCAST.
func reuseListenConfig() net.ListenConfig {
	return net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				optErr = errors.Join(
					syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1),
					syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort(), 1),
					syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1),
				)
			})
			return errors.Join(err, optErr)
		},
	}
}

// prepareTerminal reports whether f is a terminal that understands ANSI
// escape sequences.
func prepareTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0 && os.Getenv("TERM") != "dumb"
}
