package main

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

const (
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
	cyan   = "36"
)

// UI serializes output from concurrent goroutines. While a prompt is shown,
// new lines are printed above it.
type UI struct {
	mu     sync.Mutex
	out    io.Writer
	log    io.Writer // optional plain-text transcript
	tty    bool      // out understands cursor movement
	color  bool
	prompt string // currently visible prompt, or ""
}

func newUI(out *os.File) *UI {
	tty := prepareTerminal(out)
	return &UI{out: out, tty: tty, color: tty && os.Getenv("NO_COLOR") == ""}
}

func (u *UI) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *UI) println(line string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.printLocked(line)
}

func (u *UI) printLocked(line string) {
	if u.prompt != "" {
		line = "\r\x1b[K" + line
	}
	fmt.Fprint(u.out, line+"\n"+u.prompt)
}

// Prompt shows a prompt. It does nothing when output is not a terminal.
func (u *UI) Prompt(text string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.tty {
		u.prompt = u.paint(cyan, text) + " "
		fmt.Fprint(u.out, u.prompt)
	}
}

// PromptDone records that the user pressed Enter, ending the prompt's line.
func (u *UI) PromptDone() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.prompt = ""
}

// Progress redraws a status line in place; done ends it.
func (u *UI) Progress(text string, done bool) {
	if !u.tty {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprint(u.out, "\r\x1b[K"+text)
	if done {
		fmt.Fprintln(u.out)
	}
}

// Info prints a status line.
func (u *UI) Info(format string, args ...any) {
	u.println(u.paint(dim, "* "+fmt.Sprintf(format, args...)))
}

// Success prints a confirmation.
func (u *UI) Success(format string, args ...any) {
	u.println(u.paint(green, "✓ "+fmt.Sprintf(format, args...)))
}

// Warn prints a problem that does not stop the program.
func (u *UI) Warn(format string, args ...any) {
	u.println(u.paint(yellow, "! "+fmt.Sprintf(format, args...)))
}

// Message prints and logs a received message.
func (u *UI) Message(from, text string) {
	now := time.Now()
	u.println(u.paint(dim, now.Format("15:04")) + " " + u.paint(bold+";"+green, from) + ": " + text)
	u.record(now, "%s: %s", from, text)
}

// File prints and logs a received file.
func (u *UI) File(from, path string, size int64) {
	u.Success("saved %s (%s) from %s", path, formatSize(size), from)
	u.record(time.Now(), "%s sent a file: %s (%d bytes)", from, path, size)
}

// Sent logs something we sent.
func (u *UI) Sent(from, to, text string) {
	u.record(time.Now(), "%s -> %s: %s", from, to, text)
}

func (u *UI) record(at time.Time, format string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.log == nil {
		return
	}
	if _, err := fmt.Fprintf(u.log, "%s %s\n", at.Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...)); err != nil {
		u.log = nil
		u.printLocked(u.paint(red, fmt.Sprintf("! logging stopped: %v", err)))
	}
}

// PrintPeers prints a table of peers.
func (u *UI) PrintPeers(peers []Peer) {
	if len(peers) == 0 {
		u.println("No users online.")
		return
	}
	u.println(u.paint(bold, fmt.Sprintf("%-20s %s", "USER", "ADDRESS")))
	for _, p := range peers {
		u.println(fmt.Sprintf("%-20s %s", p.Username, p.Addr()))
	}
}

const banner = `
   ██████╗  █████╗  █████╗ ██╗  ██╗ █████╗ ████████╗
  ██╔════╝ ██╔══██╗██╔══██╗██║  ██║██╔══██╗╚══██╔══╝
  ██║  ███╗██║  ██║██║  ╚═╝███████║███████║   ██║
  ██║   ██║██║  ██║██║  ██╗██╔══██║██╔══██║   ██║
  ╚██████╔╝╚█████╔╝╚█████╔╝██║  ██║██║  ██║   ██║
   ╚═════╝  ╚════╝  ╚════╝ ╚═╝  ╚═╝╚═╝  ╚═╝   ╚═╝
  P2P chat and file transfer on your LAN
`

// Banner prints the logo on terminals.
func (u *UI) Banner() {
	if u.tty {
		u.println(u.paint(green, banner))
	}
}
