package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Server receives messages and files over TCP.
type Server struct {
	ln          net.Listener
	ui          *UI
	dir         string // where received files are stored
	acceptFiles bool
}

// listenTCP binds the port, so that a port conflict is reported at startup.
func listenTCP(port, dir string, acceptFiles bool, ui *UI) (*Server, error) {
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return nil, fmt.Errorf("cannot listen on TCP port %s (is gochat already running? try another -port): %w", port, err)
	}
	return &Server{ln: ln, ui: ui, dir: dir, acceptFiles: acceptFiles}, nil
}

// Serve accepts connections until Close is called.
func (s *Server) Serve() {
	for {
		conn, err := s.ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			s.ui.Warn("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go s.handle(conn)
	}
}

// Close stops accepting connections.
func (s *Server) Close() { s.ln.Close() }

func (s *Server) handle(raw net.Conn) {
	defer raw.Close()
	conn := idleConn{raw}
	reader := bufio.NewReaderSize(conn, maxHeader)

	line, err := reader.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			refuse(conn, "header too long")
		}
		return // otherwise a port scan or a dropped connection
	}
	header := strings.TrimRight(string(line), "\r\n")
	kind, rest, _ := strings.Cut(header, "|")
	sender, payload, ok := strings.Cut(rest, "|")
	sender = clean(sender)
	if !ok || sender == "" {
		refuse(conn, "malformed header")
		return
	}

	switch kind {
	case "MSG":
		s.ui.Message(sender, clean(payload))
		fmt.Fprint(conn, "OK\n")
	case "FILE":
		sum, err := s.receiveFile(sender, payload, reader)
		if err != nil {
			s.ui.Warn("file from %s not received: %v", sender, err)
			refuse(conn, err.Error())
			return
		}
		fmt.Fprintf(conn, "OK %s\n", sum)
	default:
		refuse(conn, "unknown message type")
	}
}

// refuse reports an error, then briefly discards what the peer is still
// sending: closing with unread data would reset the connection and could
// destroy the reply before the peer sees it.
func refuse(conn net.Conn, reason string) {
	fmt.Fprintf(conn, "ERR %s\n", clean(reason))
	done := time.AfterFunc(2*time.Second, func() { conn.Close() })
	defer done.Stop()
	io.Copy(io.Discard, conn)
}

// receiveFile stores "<filename>|<size>" from r and returns its SHA-256.
func (s *Server) receiveFile(sender, payload string, r io.Reader) (string, error) {
	i := strings.LastIndex(payload, "|")
	if i < 0 {
		return "", errors.New("malformed file header")
	}
	size, err := strconv.ParseInt(payload[i+1:], 10, 64)
	if err != nil || size < 0 {
		return "", errors.New("invalid file size")
	}
	if !s.acceptFiles {
		return "", errors.New("this peer does not accept files")
	}

	out, err := createUnique(s.dir, safeFilename(payload[:i]))
	if err != nil {
		s.ui.Warn("%v", err)
		return "", errors.New("could not create the file")
	}
	path := out.Name()
	s.ui.Info("receiving %s (%s) from %s", filepath.Base(path), formatSize(size), sender)

	hash := sha256.New()
	_, err = io.CopyN(io.MultiWriter(out, hash), r, size)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path) // our own partial file: createUnique never reuses one
		if errors.Is(err, io.EOF) {
			err = errors.New("the sender disconnected before the end")
		}
		return "", err
	}
	s.ui.File(sender, path, size)
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// createUnique creates name in dir, or "name (1).ext" and so on if it is
// taken. It never opens an existing file.
func createUnique(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" { // dotfile such as ".env"
		stem, ext = name, ""
	}
	for i := range 10000 {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		f, err := os.OpenFile(filepath.Join(dir, candidate), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("too many files named %q in %s", name, dir)
}
