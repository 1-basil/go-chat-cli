<div align="center">

# GoChat CLI

**Chat and send files on your local network. No internet, no server, no accounts.**

[![CI](https://github.com/1-basil/go-chat-cli/actions/workflows/ci.yml/badge.svg)](https://github.com/1-basil/go-chat-cli/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/1-basil/go-chat-cli)](https://github.com/1-basil/go-chat-cli/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)](https://go.dev)

<img src="docs/alice.png" width="49%" alt="Alice chatting with Bob, sending him slides.pdf and listing online users">
<img src="docs/bob.png" width="49%" alt="Bob's side of the chat, receiving slides.pdf and messaging Carol">

</div>

GoChat finds other users on the same LAN by UDP broadcast and exchanges messages
and files with them directly over TCP. It is a single binary written with only
the Go standard library.

## Features

- **Automatic discovery**: see who is online, joining and leaving
- **Interactive chat** with several people, and file transfers in the background
- **One-line sending** of messages and files, for scripts and quick notes
- **Send to everyone** online at once
- **Delivery confirmation**, with SHA-256 verification for files
- **Safe receiving**: existing files are never overwritten, and terminal escape
  sequences in incoming text are removed
- **Conversation log** in plain text, if you want one

## Install

Download the archive for your system from the
[latest release](https://github.com/1-basil/go-chat-cli/releases/latest),
unpack it, and put `gochat` in a folder on your `PATH`.

Or build it with Go 1.25 or newer:

```bash
git clone https://github.com/1-basil/go-chat-cli.git
cd go-chat-cli
go build -o gochat .        # on Windows: go build -o gochat.exe .
```

The first time you listen or chat, your firewall may ask for permission. Allow
it on private networks, or others will not be able to reach you.

## Usage

### Chat

```bash
gochat -chat -u bob               # pick someone with /to
gochat -chat -u bob -to alice     # start with alice
gochat -chat -u bob -ip 10.0.0.5  # skip discovery
```

| In the chat | |
|:--|:--|
| `/to <user>` | choose who you are talking to |
| `/msg <user> <text>` | send one message to someone else |
| `/all <text>` | send a message to everyone online |
| `/send <file>` | send a file to the current user |
| `/users` | list who is online |
| `/help`, `/quit` | show the commands, leave |

### Receive

```bash
gochat -listen -u alice
gochat -listen -u alice -dir ~/inbox -log chat.log
```

<img src="docs/listen.png" width="60%" alt="Carol listening for messages">

Received files go to `downloads` in the current folder unless you set `-dir`.

### Send

```bash
gochat -to alice -m "Hello!"              # you appear as your hostname
gochat -u bob -to alice -m "Hello!"       # you appear as bob
gochat -u bob -to alice -t report.pdf
gochat -u bob -all -m "Lunch?"
gochat -ip 10.0.0.5:9000 -m "Hi"          # skip discovery
gochat -users                             # who is online?
```

The short form `gochat -u alice -m "Hi"` also works: without `-to`, `-all` or
`-chat`, `-u` names the recipient.

### Flags

| Flag | Description | Default |
|:--|:--|:--|
| `-listen` | receive messages and files until Ctrl+C | |
| `-chat` | start an interactive chat | |
| `-users` | list online users and exit | |
| `-u` | your name | hostname (required for `-listen` and `-chat`) |
| `-to` | user to send to or chat with | |
| `-all` | send to everyone online | |
| `-m` | text to send | |
| `-t` | file to send | |
| `-ip` | peer address, `host` or `host:port` | |
| `-port` | TCP port to listen on, and the default port for `-ip` | `8080` |
| `-dir` | folder for received files | `downloads` |
| `-no-files` | refuse incoming files | |
| `-log` | append the conversation to this file | |
| `-version` | print the version and exit | |

The exit code is 0 on success, 1 on failure and 2 for invalid arguments. Set
`NO_COLOR` to turn colors off.

## Security

GoChat is meant for networks you trust. Traffic is **not encrypted**, and names
are **not verified**: anyone on the network can read it or claim to be someone
else. While you listen or chat, anyone who can reach your port can send you
files unless you use `-no-files`.

## How it works

| | |
|:--|:--|
| UDP 9999 | `DISCOVER:<name>:<port>` every 5 seconds; `GOCHAT-WHO` asks for an immediate answer; `GOCHAT-BYE:<name>:<port>` on exit |
| TCP 8080 | `MSG\|<sender>\|<text>` or `FILE\|<sender>\|<name>\|<size>` followed by the data; answered with `OK` or `ERR <reason>` |

Peers that stay silent for 30 seconds are dropped. Builds from before v1.0.0 can
exchange messages and files with current ones, but they do not confirm delivery
and `-users` may miss them.

| File | Role |
|:--|:--|
| `main.go` | flags and modes |
| `chat.go` | interactive chat and delivery reports |
| `client.go`, `server.go` | sending and receiving over TCP |
| `discovery.go`, `peer.go` | finding and tracking peers |
| `protocol.go` | limits, validation and sanitizing |
| `ui.go` | terminal output and logging |
| `platform_*.go` | socket and terminal setup per system |

Run the tests with `go test ./...`.
