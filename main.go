// Command gochat is a serverless chat and file transfer tool for the LAN.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
)

// version is set by release builds with -ldflags "-X main.version=v1.2.3".
var version string

type options struct {
	listen, chat, users, all, noFiles, version bool
	user, to, message, file, ip, port          string
	dir, logPath                               string
}

const usage = `gochat - chat and send files on your local network, without a server

Usage:
  gochat -listen -u <you>                    receive messages and files
  gochat -chat -u <you> [-to <user>]         interactive chat
  gochat -users                              list who is online
  gochat [-u <you>] -to <user> -m <text>     send a message
  gochat [-u <you>] -to <user> -t <file>     send a file
  gochat [-u <you>] -all -m <text>           send to everyone online

Without -to, -all or -chat, -u names the recipient: gochat -u alice -m "Hi"

Flags:
`

func parseOptions(args []string, output io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("gochat", flag.ContinueOnError)
	fs.SetOutput(output)
	fs.BoolVar(&o.listen, "listen", false, "receive messages and files until Ctrl+C")
	fs.BoolVar(&o.chat, "chat", false, "start an interactive chat")
	fs.BoolVar(&o.users, "users", false, "list online users and exit")
	fs.StringVar(&o.user, "u", "", "your `name` (default: hostname); the recipient in the short send form")
	fs.StringVar(&o.to, "to", "", "`user` to send to or chat with")
	fs.BoolVar(&o.all, "all", false, "send to everyone online")
	fs.StringVar(&o.message, "m", "", "`text` to send")
	fs.StringVar(&o.file, "t", "", "`file` to send")
	fs.StringVar(&o.ip, "ip", "", "peer `address` (host or host:port), skipping discovery")
	fs.StringVar(&o.port, "port", "8080", "TCP `port` to listen on, and the default port for -ip")
	fs.StringVar(&o.dir, "dir", "downloads", "`folder` for received files")
	fs.BoolVar(&o.noFiles, "no-files", false, "refuse incoming files")
	fs.StringVar(&o.logPath, "log", "", "append the conversation to this `file`")
	fs.BoolVar(&o.version, "version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprint(output, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	return o, o.validate(fs.Args())
}

func (o *options) validate(extra []string) error {
	if len(extra) > 0 {
		return fmt.Errorf("unexpected argument %q (put quotes around text with spaces)", extra[0])
	}
	if o.version {
		return nil
	}
	if !validPort(o.port) {
		return fmt.Errorf("invalid port %q", o.port)
	}
	sending := o.message != "" || o.file != ""
	modes := 0
	for _, on := range []bool{o.listen, o.chat, o.users, sending} {
		if on {
			modes++
		}
	}
	switch {
	case modes == 0:
		return errors.New("nothing to do: use -listen, -chat, -users, -m or -t")
	case modes > 1:
		return errors.New("-listen, -chat, -users and sending (-m, -t) cannot be combined")
	case o.all && !sending:
		return errors.New("-all needs -m or -t")
	case o.all && (o.to != "" || o.ip != ""):
		return errors.New("-all cannot be combined with -to or -ip")
	case (o.listen || o.chat) && o.user == "":
		return errors.New("choose your name with -u")
	}
	if sending && !o.all && o.to == "" {
		if o.user == "" && o.ip == "" {
			return errors.New("who should receive this? use -to, -ip or -all")
		}
		// Short form: -u is the recipient and we send as the hostname.
		o.to, o.user = o.user, ""
	}
	if o.user == "" {
		o.user = defaultName()
	}
	if o.ip != "" {
		addr, err := parseAddr(o.ip, o.port)
		if err != nil {
			return err
		}
		o.ip = addr
		if o.to == "" {
			o.to = addr
		}
	}
	if o.listen || o.chat || sending {
		return validateName(o.user)
	}
	return nil
}

func main() {
	o, err := parseOptions(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "gochat: %v\nRun 'gochat -h' for help.\n", err)
		os.Exit(2)
	}
	if err := run(o); err != nil {
		fmt.Fprintf(os.Stderr, "gochat: %v\n", err)
		os.Exit(1)
	}
}

func run(o options) error {
	ui := newUI(os.Stdout)
	if o.version {
		ui.println("gochat " + versionString())
		return nil
	}
	if o.logPath != "" {
		f, err := os.OpenFile(o.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("cannot open the log: %w", err)
		}
		defer f.Close()
		ui.log = f
	}
	switch {
	case o.users:
		ui.Info("looking for users...")
		peers, err := scan(scanTime, nil)
		if err != nil {
			return err
		}
		ui.PrintPeers(peers.All())
		return nil
	case o.listen, o.chat:
		return runOnline(o, ui)
	default:
		return runSend(o, ui)
	}
}

// runOnline handles the modes in which others can see and reach us.
func runOnline(o options, ui *UI) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	server, err := listenTCP(o.port, o.dir, !o.noFiles, ui)
	if err != nil {
		return err
	}
	defer server.Close()
	if o.listen {
		ui.Banner()
	}
	ui.Info("you are %s on TCP port %s", o.user, o.port)
	if o.noFiles {
		ui.Info("incoming files are refused")
	} else {
		ui.Info("incoming files are saved in %s", o.dir)
	}
	go server.Serve()

	peers := NewPeerTable()
	if d, err := startDiscovery(ctx, o.user, o.port, ui); err != nil {
		ui.Warn("discovery is off, use -ip instead: %v", err)
	} else {
		defer d.Close()
		peers = d.peers
	}

	done := make(chan error, 1)
	if o.chat {
		c := &Chat{name: o.user, peers: peers, ui: ui, target: o.to, targetAddr: o.ip}
		go func() { done <- c.Run(os.Stdin) }()
	}
	select {
	case err = <-done:
	case <-ctx.Done():
		ui.PromptDone()
		ui.println("")
	}
	ui.Info("goodbye")
	return err
}

func runSend(o options, ui *UI) error {
	send := func(addr, to string, progress bool) error {
		if o.message != "" {
			if err := deliverMessage(ui, addr, o.user, to, o.message); err != nil {
				return err
			}
		}
		if o.file != "" {
			return deliverFile(ui, addr, o.user, to, o.file, progress)
		}
		return nil
	}

	if o.all {
		ui.Info("looking for users...")
		peers, err := scan(scanTime, nil)
		if err != nil {
			return err
		}
		others := slices.DeleteFunc(peers.All(), func(p Peer) bool {
			return strings.EqualFold(p.Username, o.user)
		})
		return forEachPeer(others, func(p Peer) error { return send(p.Addr(), p.Username, false) })
	}
	if o.ip != "" {
		return send(o.ip, o.to, true)
	}
	ui.Info("looking for %s...", o.to)
	p, err := findPeer(o.to)
	if err != nil {
		return err
	}
	return send(p.Addr(), p.Username, true)
}

func versionString() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
