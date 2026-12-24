package main

import (
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer that goroutines may share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startTestServer(t *testing.T, acceptFiles bool) (addr, dir string, out *syncBuffer) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dir, out = t.TempDir(), &syncBuffer{}
	s := &Server{ln: ln, ui: &UI{out: out}, dir: dir, acceptFiles: acceptFiles}
	go s.Serve()
	t.Cleanup(s.Close)
	return ln.Addr().String(), dir, out
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMessageArrivesIntact(t *testing.T) {
	addr, _, out := startTestServer(t, true)
	ok, err := sendMessage(addr, "bob", "run a|grep b|wc\r\n\nsecond line")
	if err != nil || !ok {
		t.Fatalf("confirmed=%v err=%v", ok, err)
	}
	for _, want := range []string{"bob: run a|grep b|wc\n", "bob: second line\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
}

func TestMessageLimits(t *testing.T) {
	addr, _, out := startTestServer(t, true)
	if ok, err := sendMessage(addr, "bob", strings.Repeat("x", maxBody)); err != nil || !ok {
		t.Errorf("longest message: confirmed=%v err=%v", ok, err)
	}
	if !strings.Contains(out.String(), strings.Repeat("x", maxBody)) {
		t.Error("longest message was truncated")
	}
	if _, err := sendMessage(addr, "bob", strings.Repeat("x", maxBody+1)); err == nil {
		t.Error("oversized message was accepted")
	}
	if _, err := sendMessage(addr, "bob", " \n "); err == nil {
		t.Error("blank message was accepted")
	}
}

func TestEscapeSequencesAreStripped(t *testing.T) {
	addr, _, out := startTestServer(t, true)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "MSG|ev\x1b[31mil|\x1b]0;owned\x07hi\n")
	io.ReadAll(conn)
	if s := out.String(); strings.ContainsAny(s, "\x1b\x07") || !strings.Contains(s, "hi") {
		t.Errorf("unsafe output %q", s)
	}
}

func TestFileTransferNeverOverwrites(t *testing.T) {
	addr, dir, _ := startTestServer(t, true)
	first := make([]byte, 3<<20)
	rand.New(rand.NewSource(1)).Read(first)
	for _, data := range [][]byte{first, []byte("second"), {}} {
		if ok, err := sendFile(addr, "bob", writeFile(t, "a.bin", data), nil); err != nil || !ok {
			t.Fatalf("confirmed=%v err=%v", ok, err)
		}
	}
	for name, want := range map[string][]byte{"a.bin": first, "a (1).bin": []byte("second"), "a (2).bin": {}} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %d bytes, want %d (err %v)", name, len(got), len(want), err)
		}
	}
}

func TestFileRefusedReachesSender(t *testing.T) {
	addr, dir, _ := startTestServer(t, false)
	_, err := sendFile(addr, "bob", writeFile(t, "big.bin", make([]byte, 64<<20)), nil)
	if err == nil || !strings.Contains(err.Error(), "does not accept files") {
		t.Errorf("err = %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files were written: %v", entries)
	}
}

func TestPartialFileIsRemoved(t *testing.T) {
	addr, dir, out := startTestServer(t, true)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(conn, "FILE|bob|x.txt|100\nshort")
	conn.(*net.TCPConn).CloseWrite()
	reply, _ := io.ReadAll(conn)
	conn.Close()
	if !strings.HasPrefix(string(reply), "ERR") || !strings.Contains(out.String(), "disconnected") {
		t.Errorf("reply %q, output %q", reply, out)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("partial file left behind: %v", entries)
	}
}

func TestPathTraversalStaysInDownloadDir(t *testing.T) {
	addr, dir, _ := startTestServer(t, true)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "FILE|bob|../..\\../evil.txt|2\nhi")
	io.ReadAll(conn)
	if _, err := os.Stat(filepath.Join(dir, "evil.txt")); err != nil {
		t.Error(err)
	}
}

// Builds before v1.0.0 read the item and hang up without replying.
func TestOlderReceiverIsUnconfirmed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			io.Copy(io.Discard, conn)
			conn.Close()
		}
	}()
	if ok, err := sendMessage(ln.Addr().String(), "bob", "hi"); ok || err != nil {
		t.Errorf("message: confirmed=%v err=%v", ok, err)
	}
	if ok, err := sendFile(ln.Addr().String(), "bob", writeFile(t, "a", []byte("hi")), nil); ok || err != nil {
		t.Errorf("file: confirmed=%v err=%v", ok, err)
	}
}

func TestSafeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"report.pdf":         "report.pdf",
		"/etc/passwd":        "passwd",
		`C:\Windows\foo.dll`: "foo.dll",
		"..":                 "unnamed",
		"":                   "unnamed",
		"a.txt:stream":       "a.txt_stream",
		"con.txt":            "_con.txt",
		"COM1":               "_COM1",
		"comb.txt":           "comb.txt",
		"trailing. . ":       "trailing",
		"a|b\n.txt":          "a_b.txt",
		".env":               ".env",
	} {
		if got := safeFilename(in); got != want {
			t.Errorf("safeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseAnnouncement(t *testing.T) {
	if n, p, ok := parseAnnouncement("DISCOVER:alice:8080", announcePrefix); !ok || n != "alice" || p != "8080" {
		t.Errorf("got %q %q %v", n, p, ok)
	}
	for _, bad := range []string{"", "DISCOVER:", "DISCOVER:alice", "DISCOVER::80", "DISCOVER:a:0", "DISCOVER:a:99999", "HELLO:a:80"} {
		if _, _, ok := parseAnnouncement(bad, announcePrefix); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDirectedBroadcast(t *testing.T) {
	ip, n, _ := net.ParseCIDR("192.168.5.7/22")
	n.IP = ip
	if got := directedBroadcast(n).String(); got != "192.168.7.255" {
		t.Errorf("got %s", got)
	}
}

func TestPeerTable(t *testing.T) {
	pt := NewPeerTable()
	if !pt.Set("Bob", "10.0.0.2", "80") || pt.Set("bob", "10.0.0.2", "80") {
		t.Error("isNew is wrong")
	}
	pt.Set("alice", "10.0.0.3", "80")
	if all := pt.All(); len(all) != 2 || all[0].Username != "alice" {
		t.Errorf("All = %v", all)
	}
	if pt.Remove("bob", "10.9.9.9", "80") {
		t.Error("another host could remove bob")
	}
	if !pt.Remove("BOB", "10.0.0.2", "80") {
		t.Error("bob could not leave")
	}
	if len(pt.Cleanup(time.Hour)) != 0 || len(pt.Cleanup(-time.Second)) != 1 {
		t.Error("Cleanup removed the wrong peers")
	}
}

func TestParseOptions(t *testing.T) {
	host := defaultName()
	for _, c := range []struct{ args, user, to, ip string }{
		{"-u alice -m hi", host, "alice", ""},
		{"-u bob -to alice -m hi", "bob", "alice", ""},
		{"-u bob -all -m hi", "bob", "", ""},
		{"-u alice -ip 10.0.0.5 -m hi", host, "alice", "10.0.0.5:8080"},
		{"-ip 10.0.0.5:9000 -m hi", host, "10.0.0.5:9000", "10.0.0.5:9000"},
		{"-chat -u bob -ip 10.0.0.5 -port 81", "bob", "10.0.0.5:81", "10.0.0.5:81"},
		{"-chat -u bob", "bob", "", ""},
	} {
		o, err := parseOptions(strings.Fields(c.args), io.Discard)
		if err != nil || o.user != c.user || o.to != c.to || o.ip != c.ip {
			t.Errorf("%s: user=%q to=%q ip=%q err=%v", c.args, o.user, o.to, o.ip, err)
		}
	}
	for _, args := range []string{"", "-listen", "-chat", "-m hi", "-listen -users", "-all -to bob -m x",
		"-u a|b -listen", "-u bob -listen -port 0", "-to bob -m hello world"} {
		if _, err := parseOptions(strings.Fields(args), io.Discard); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func TestChatCommands(t *testing.T) {
	addr, _, received := startTestServer(t, true)
	host, port, _ := net.SplitHostPort(addr)
	peers := NewPeerTable()
	peers.Set("alice", host, port)

	out := &syncBuffer{}
	c := &Chat{name: "bob", peers: peers, ui: &UI{out: out}}
	file := writeFile(t, "my notes.txt", []byte("notes"))
	input := strings.Join([]string{"too early", "/to ghost", "/to ALICE", "plain", "//slash",
		"/msg alice direct", "/all everyone", `/send "` + file + `"`, "/nope", "/quit", "after quit"}, "\n")
	if err := c.Run(strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bob: plain\n", "bob: /slash\n", "bob: direct\n", "bob: everyone\n", "my notes.txt"} {
		if !strings.Contains(received.String(), want) {
			t.Errorf("alice did not get %q: %s", want, received)
		}
	}
	if s := received.String(); strings.Contains(s, "too early") || strings.Contains(s, "after quit") {
		t.Errorf("unexpected delivery: %s", s)
	}
	for _, want := range []string{"nobody selected", "ghost is not online", "unknown command /nope", "checksum verified"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("chat output lacks %q: %s", want, out)
		}
	}
}
