package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

const chatHelp = `  /to <user>          choose who you are talking to
  /msg <user> <text>  send one message to someone else
  /all <text>         send a message to everyone online
  /send <file>        send a file to the current user
  /users              list who is online
  /quit               leave
  Start a line with // to send text that begins with a slash.`

// Chat is an interactive session.
type Chat struct {
	name  string
	peers *PeerTable
	ui    *UI

	target     string // username or fixed address of the current partner
	targetAddr string // set when the partner was given by address

	uploads sync.WaitGroup
}

var errQuit = errors.New("quit")

// Run reads lines from in until EOF or /quit.
func (c *Chat) Run(in io.Reader) error {
	c.ui.Info("type a message and press Enter, or /help for commands")
	defer c.uploads.Wait()

	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	for {
		c.ui.Prompt(c.name + " → " + c.partner() + " >")
		if !lines.Scan() {
			c.ui.PromptDone()
			return lines.Err()
		}
		c.ui.PromptDone()
		if err := c.handle(strings.TrimSpace(lines.Text())); errors.Is(err, errQuit) {
			return nil
		} else if err != nil {
			c.ui.Warn("%v", err)
		}
	}
}

func (c *Chat) partner() string {
	if c.target == "" {
		return "nobody"
	}
	return c.target
}

func (c *Chat) handle(line string) error {
	if line == "" {
		return nil
	}
	if !strings.HasPrefix(line, "/") {
		return c.sendToTarget(line)
	}
	if strings.HasPrefix(line, "//") {
		return c.sendToTarget(line[1:])
	}

	cmd, arg, _ := strings.Cut(line, " ")
	arg = strings.TrimSpace(arg)
	switch cmd {
	case "/help":
		c.ui.println(chatHelp)
	case "/users":
		c.ui.PrintPeers(c.peers.All())
	case "/to":
		p, err := c.lookup(arg)
		if err != nil {
			return err
		}
		c.target, c.targetAddr = p.Username, ""
	case "/msg":
		name, text, _ := strings.Cut(arg, " ")
		if name == "" || strings.TrimSpace(text) == "" {
			return errors.New("usage: /msg <user> <text>")
		}
		p, err := c.lookup(name)
		if err != nil {
			return err
		}
		return deliverMessage(c.ui, p.Addr(), c.name, p.Username, text)
	case "/all":
		if arg == "" {
			return errors.New("usage: /all <text>")
		}
		return forEachPeer(c.peers.All(), func(p Peer) error {
			return deliverMessage(c.ui, p.Addr(), c.name, p.Username, arg)
		})
	case "/send":
		return c.sendFile(strings.Trim(arg, `"'`))
	case "/quit", "/exit":
		return errQuit
	default:
		return fmt.Errorf("unknown command %s (try /help)", cmd)
	}
	return nil
}

func (c *Chat) lookup(name string) (Peer, error) {
	if name == "" {
		return Peer{}, errors.New("which user? (see /users)")
	}
	p, ok := c.peers.Get(name)
	if !ok {
		return Peer{}, fmt.Errorf("%s is not online (see /users)", name)
	}
	return p, nil
}

// address resolves the current partner each time, since their address may
// change while we chat.
func (c *Chat) address() (string, error) {
	if c.targetAddr != "" {
		return c.targetAddr, nil
	}
	if c.target == "" {
		return "", errors.New("nobody selected: use /to <user> first (see /users)")
	}
	p, err := c.lookup(c.target)
	return p.Addr(), err
}

func (c *Chat) sendToTarget(text string) error {
	addr, err := c.address()
	if err != nil {
		return err
	}
	return deliverMessage(c.ui, addr, c.name, c.target, text)
}

// sendFile uploads in the background so the conversation can continue.
func (c *Chat) sendFile(path string) error {
	if path == "" {
		return errors.New("usage: /send <file>")
	}
	addr, err := c.address()
	if err != nil {
		return err
	}
	to := c.target
	c.uploads.Go(func() {
		if err := deliverFile(c.ui, addr, c.name, to, path, false); err != nil {
			c.ui.Warn("%v", err)
		}
	})
	return nil
}

// deliverMessage sends a message and reports the outcome.
func deliverMessage(ui *UI, addr, from, to, text string) error {
	confirmed, err := sendMessage(addr, from, text)
	if err != nil {
		return fmt.Errorf("message to %s failed: %w", to, err)
	}
	ui.Sent(from, to, text)
	if confirmed {
		ui.Success("delivered to %s", to)
	} else {
		ui.Info("sent to %s (no confirmation; they may run an older version)", to)
	}
	return nil
}

// deliverFile sends a file and reports the outcome.
func deliverFile(ui *UI, addr, from, to, path string, showProgress bool) error {
	var progress func(sent, total int64)
	if showProgress {
		progress = func(sent, total int64) {
			percent := int64(100)
			if total > 0 {
				percent = sent * 100 / total
			}
			const width = 30
			filled := int(percent) * width / 100
			ui.Progress(fmt.Sprintf("  [%s%s] %3d%%  %s / %s", strings.Repeat("#", filled),
				strings.Repeat("-", width-filled), percent, formatSize(sent), formatSize(total)), sent == total)
		}
	}
	confirmed, err := sendFile(addr, from, path, progress)
	if err != nil {
		return fmt.Errorf("sending %s to %s failed: %w", path, to, err)
	}
	ui.Sent(from, to, "[file] "+path)
	if confirmed {
		ui.Success("%s delivered to %s (checksum verified)", path, to)
	} else {
		ui.Info("%s sent to %s (no confirmation; they may run an older version)", path, to)
	}
	return nil
}

// forEachPeer runs send for all peers at once and joins the errors.
func forEachPeer(peers []Peer, send func(Peer) error) error {
	if len(peers) == 0 {
		return errors.New("nobody else is online")
	}
	errs := make([]error, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { errs[i] = send(p) })
	}
	wg.Wait()
	return errors.Join(errs...)
}
