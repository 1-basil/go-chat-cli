package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Wire format (TCP, one item per connection):
//
//	MSG|<sender>|<body>\n
//	FILE|<sender>|<filename>|<size>\n<size bytes>
//
// The receiver answers with "OK\n", "OK <sha256>\n" (files) or "ERR <reason>\n".
// Builds older than v1.0.0 close the connection without answering, which
// senders report as "unconfirmed" rather than as a failure.
const (
	maxHeader   = 64 << 10 // longest accepted header line, in bytes
	maxBody     = 60 << 10 // longest message line we send, in bytes
	maxNameLen  = 32
	dialTimeout = 5 * time.Second
	replyWait   = 5 * time.Second
	idleTimeout = 30 * time.Second
)

// validateName checks a username. '|' and ':' are protocol separators, and
// spaces would make chat commands such as "/msg bob hi" ambiguous.
func validateName(name string) error {
	if name == "" {
		return errors.New("username is empty")
	}
	if len([]rune(name)) > maxNameLen {
		return fmt.Errorf("username is longer than %d characters", maxNameLen)
	}
	for _, r := range name {
		if r == '|' || r == ':' || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return fmt.Errorf("username %q may not contain spaces, '|', ':' or control characters", name)
		}
	}
	return nil
}

// defaultName derives a valid username from the hostname.
func defaultName() string {
	host, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	if r := []rune(host); len(r) > maxNameLen {
		host = string(r[:maxNameLen])
	}
	if validateName(host) != nil {
		return "unknown"
	}
	return host
}

func validPort(port string) bool {
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// parseAddr turns "host" or "host:port" into a dialable address.
func parseAddr(s, defaultPort string) (string, error) {
	host, port := s, defaultPort
	if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
	}
	host = strings.Trim(host, "[]")
	if host == "" || !validPort(port) {
		return "", fmt.Errorf("invalid address %q (expected host or host:port)", s)
	}
	return net.JoinHostPort(host, port), nil
}

// clean strips control characters from text received from the network, so a
// peer cannot send escape sequences to our terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// safeFilename reduces a peer-supplied name to a plain file name that is valid
// on every platform and cannot leave the download directory.
func safeFilename(name string) string {
	name = clean(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" {
		return "unnamed"
	}
	// Windows maps device names to devices whatever their extension.
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimSpace(stem)
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "_" + name
	}
	if r := []rune(stem); len(r) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) &&
		strings.ContainsRune("0123456789¹²³", r[3]) {
		return "_" + name
	}
	return name
}

// formatSize renders a byte count for humans.
func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f, unit := float64(n)/1024, 0
	for f >= 1024 && unit < 3 {
		f /= 1024
		unit++
	}
	return fmt.Sprintf("%.1f %s", f, []string{"KB", "MB", "GB", "TB"}[unit])
}

// idleConn fails a read or write that makes no progress for idleTimeout,
// without limiting how long a whole transfer may take.
type idleConn struct{ net.Conn }

func (c idleConn) Read(p []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(idleTimeout))
	return c.Conn.Read(p)
}

func (c idleConn) Write(p []byte) (int, error) {
	c.SetWriteDeadline(time.Now().Add(idleTimeout))
	return c.Conn.Write(p)
}
