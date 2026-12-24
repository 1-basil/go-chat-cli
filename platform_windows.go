//go:build windows

package main

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// reuseListenConfig returns a config that sets SO_REUSEADDR, so several gochat
// processes can share the discovery port, and SO_BROADCAST.
func reuseListenConfig() net.ListenConfig {
	return net.ListenConfig{
		Control: func(_, _ string, c syscall.RawConn) error {
			var optErr error
			err := c.Control(func(fd uintptr) {
				h := syscall.Handle(fd)
				optErr = errors.Join(
					syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1),
					syscall.SetsockoptInt(h, syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1),
				)
			})
			return errors.Join(err, optErr)
		},
	}
}

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

// prepareTerminal reports whether f is a console that understands ANSI escape
// sequences, turning that support on if necessary.
func prepareTerminal(f *os.File) bool {
	const enableVirtualTerminalProcessing = 0x4
	h := syscall.Handle(f.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) != nil {
		return false
	}
	ok, _, _ := setConsoleMode.Call(uintptr(h), uintptr(mode|enableVirtualTerminalProcessing))
	return ok != 0
}
