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
	"strings"
	"time"
)

// sendMessage delivers text to a peer. Each line travels as its own message,
// which every version of the protocol understands. confirmed reports whether
// the peer acknowledged all of them.
func sendMessage(addr, sender, text string) (confirmed bool, err error) {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = clean(line); strings.TrimSpace(line) == "" {
			continue
		}
		if len(line) > maxBody {
			return false, fmt.Errorf("message line is longer than %s; send it as a file instead", formatSize(maxBody))
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return false, errors.New("message is empty")
	}

	confirmed = true
	for _, line := range lines {
		ok, err := sendLine(addr, sender, line)
		if err != nil {
			return false, err
		}
		confirmed = confirmed && ok
	}
	return confirmed, nil
}

func sendLine(addr, sender, line string) (bool, error) {
	conn, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return false, fmt.Errorf("could not connect: %w", err)
	}
	defer conn.Close()

	conn.SetDeadline(time.Now().Add(replyWait))
	if _, err := fmt.Fprintf(conn, "MSG|%s|%s\n", sender, line); err != nil {
		return false, fmt.Errorf("could not send message: %w", err)
	}
	reply, _ := readReply(conn)
	_, confirmed, err := parseReply(reply)
	return confirmed, err
}

// sendFile streams a file to a peer. confirmed reports whether the peer
// answered with a matching SHA-256 checksum. progress may be nil.
func sendFile(addr, sender, path string, progress func(sent, total int64)) (confirmed bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", path)
	}
	size := info.Size()

	conn, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return false, fmt.Errorf("could not connect: %w", err)
	}
	defer conn.Close()

	// Listen for the reply while sending, so a refusal stops the upload early.
	replies := make(chan string, 1)
	go func() {
		reply, _ := readReply(conn)
		if strings.HasPrefix(reply, "ERR") {
			conn.Close()
		}
		replies <- reply
	}()

	w := idleConn{conn}
	if _, err := fmt.Fprintf(w, "FILE|%s|%s|%d\n", sender, safeFilename(info.Name()), size); err != nil {
		return false, fmt.Errorf("could not send file: %w", err)
	}
	hash := sha256.New()
	src := io.TeeReader(f, hash)
	if progress != nil {
		src = &progressReader{r: src, total: size, report: progress}
	}
	if _, err := io.CopyN(w, src, size); err != nil {
		if errors.Is(err, io.EOF) {
			return false, errors.New("the file got shorter while it was being sent")
		}
		select {
		case reply := <-replies:
			if _, _, refused := parseReply(reply); refused != nil {
				return false, refused
			}
		case <-time.After(time.Second):
		}
		return false, fmt.Errorf("transfer interrupted: %w", err)
	}

	select {
	case reply := <-replies:
		sum, ok, err := parseReply(reply)
		if err != nil || !ok {
			return false, err
		}
		if sum != hex.EncodeToString(hash.Sum(nil)) {
			return false, errors.New("checksum mismatch: the peer received different data")
		}
		return true, nil
	case <-time.After(idleTimeout):
		return false, nil
	}
}

func readReply(conn net.Conn) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(conn, 1024)).ReadString('\n')
	return strings.TrimSpace(line), err
}

// parseReply interprets a receiver's answer. No answer is neither confirmed
// nor an error: that is how older builds behave.
func parseReply(reply string) (detail string, confirmed bool, err error) {
	status, detail, _ := strings.Cut(reply, " ")
	switch status {
	case "OK":
		return detail, true, nil
	case "ERR":
		return "", false, fmt.Errorf("refused by peer: %s", clean(detail))
	}
	return "", false, nil
}

// progressReader reports how much has been read, at most ten times a second.
type progressReader struct {
	r      io.Reader
	sent   int64
	total  int64
	last   time.Time
	report func(sent, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.sent += int64(n)
	if p.sent == p.total || time.Since(p.last) >= 100*time.Millisecond {
		p.last = time.Now()
		p.report(p.sent, p.total)
	}
	return n, err
}
