package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// UDP packets. Builds older than v1.0.0 only know announcePrefix and ignore
// the others.
const (
	announcePrefix = "DISCOVER:"   // DISCOVER:<username>:<tcp port>
	leavePrefix    = "GOCHAT-BYE:" // GOCHAT-BYE:<username>:<tcp port>
	queryPacket    = "GOCHAT-WHO"  // ask everyone to announce themselves now

	discoveryPort     = 9999
	broadcastInterval = 5 * time.Second
	peerTTL           = 30 * time.Second
	scanTime          = 2 * time.Second
	findTimeout       = 6 * time.Second // covers one broadcastInterval of an older build
)

// Discovery announces this user on the LAN and tracks other peers.
type Discovery struct {
	name, port string
	peers      *PeerTable
	ui         *UI
	recv, send net.PacketConn
	warnClash  sync.Once
}

// startDiscovery begins announcing and listening until ctx is cancelled.
func startDiscovery(ctx context.Context, name, port string, ui *UI) (*Discovery, error) {
	lc := reuseListenConfig()
	recv, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", discoveryPort))
	if err != nil {
		return nil, fmt.Errorf("cannot listen on UDP port %d: %w", discoveryPort, err)
	}
	send, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		recv.Close()
		return nil, fmt.Errorf("cannot open the broadcast socket: %w", err)
	}
	d := &Discovery{name: name, port: port, peers: NewPeerTable(), ui: ui, recv: recv, send: send}
	go readPackets(recv, d.handle)
	go readPackets(send, d.handle) // answers to our query arrive here
	go d.run(ctx)
	return d, nil
}

func (d *Discovery) run(ctx context.Context) {
	announce := []byte(announcePrefix + d.name + ":" + d.port)
	broadcast(d.send, []byte(queryPacket))
	for i := 0; ; i++ {
		broadcast(d.send, announce)
		for _, p := range d.peers.Cleanup(peerTTL) {
			d.ui.Info("%s timed out", p.Username)
		}
		wait := broadcastInterval
		if i < 3 { // UDP is lossy: repeat quickly at first
			wait = 500 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Close tells other peers that we are leaving.
func (d *Discovery) Close() {
	broadcast(d.send, []byte(leavePrefix+d.name+":"+d.port))
	d.send.Close()
	d.recv.Close()
}

func (d *Discovery) handle(packet string, from *net.UDPAddr) {
	if packet == queryPacket {
		d.recv.WriteTo([]byte(announcePrefix+d.name+":"+d.port), from)
		return
	}
	ip := peerIP(from.IP)
	if name, port, ok := parseAnnouncement(packet, leavePrefix); ok {
		if d.peers.Remove(name, ip, port) {
			d.ui.Info("%s left", name)
		}
		return
	}
	name, port, ok := parseAnnouncement(packet, announcePrefix)
	if !ok {
		return
	}
	if strings.EqualFold(name, d.name) {
		if port != d.port || ip != "127.0.0.1" {
			d.warnClash.Do(func() {
				d.ui.Warn("someone else is using the name %q at %s:%s; pick another one with -u", name, ip, port)
			})
		}
		return
	}
	if d.peers.Set(name, ip, port) {
		d.ui.Info("%s is online (%s:%s)", name, ip, port)
	}
}

// scan asks the network who is online, without announcing us. It returns when
// limit has passed or, if done is not nil, as soon as done reports true.
func scan(limit time.Duration, done func(*PeerTable) bool) (*PeerTable, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	peers := NewPeerTable()
	found := make(chan struct{}, 1)
	handle := func(packet string, from *net.UDPAddr) {
		if name, port, ok := parseAnnouncement(packet, announcePrefix); ok {
			peers.Set(name, peerIP(from.IP), port)
			select {
			case found <- struct{}{}:
			default:
			}
		}
	}

	lc := reuseListenConfig()
	query, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return nil, fmt.Errorf("cannot open the discovery socket: %w", err)
	}
	defer query.Close()
	go readPackets(query, handle)
	// Older builds do not answer queries; catch their periodic broadcasts.
	if passive, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", discoveryPort)); err == nil {
		defer passive.Close()
		go readPackets(passive, handle)
	}

	broadcast(query, []byte(queryPacket))
	repeat := time.NewTicker(500 * time.Millisecond)
	defer repeat.Stop()
	for {
		select {
		case <-found:
			if done != nil && done(peers) {
				return peers, nil
			}
		case <-repeat.C:
			broadcast(query, []byte(queryPacket))
		case <-ctx.Done():
			return peers, nil
		}
	}
}

// findPeer looks for one user on the network.
func findPeer(name string) (Peer, error) {
	peers, err := scan(findTimeout, func(pt *PeerTable) bool {
		_, ok := pt.Get(name)
		return ok
	})
	if err != nil {
		return Peer{}, err
	}
	p, ok := peers.Get(name)
	if !ok {
		return Peer{}, fmt.Errorf("user %q was not found on the network (use -ip <address> to connect directly)", name)
	}
	return p, nil
}

// parseAnnouncement parses "<prefix><username>:<port>".
func parseAnnouncement(packet, prefix string) (name, port string, ok bool) {
	payload, ok := strings.CutPrefix(packet, prefix)
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(payload, ":")
	if i < 0 {
		return "", "", false
	}
	name, port = clean(payload[:i]), payload[i+1:]
	return name, port, name != "" && validPort(port)
}

func readPackets(pc net.PacketConn, handle func(string, *net.UDPAddr)) {
	buf := make([]byte, 1024)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Windows reports an earlier reply that nobody received here.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		if from, ok := addr.(*net.UDPAddr); ok {
			handle(string(buf[:n]), from)
		}
	}
}

// broadcast sends a packet on every network. Errors are ignored because some
// adapters (VPNs, disconnected ones) routinely reject broadcasts. Targets are
// computed each time so that joining another network just works.
func broadcast(pc net.PacketConn, packet []byte) {
	for _, ip := range broadcastIPs() {
		pc.WriteTo(packet, &net.UDPAddr{IP: ip, Port: discoveryPort})
	}
}

// broadcastIPs returns the global broadcast address, loopback, and the
// directed broadcast address of each active IPv4 network.
func broadcastIPs() []net.IP {
	ips := []net.IP{net.IPv4bcast, net.IPv4(127, 0, 0, 1)}
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				if ip := directedBroadcast(ipnet); ip != nil {
					ips = append(ips, ip)
				}
			}
		}
	}
	return ips
}

// directedBroadcast returns IP | ^mask, or nil if n is not an IPv4 network.
func directedBroadcast(n *net.IPNet) net.IP {
	ip, mask := n.IP.To4(), n.Mask
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if ip == nil || len(mask) != net.IPv4len {
		return nil
	}
	out := make(net.IP, net.IPv4len)
	for i := range out {
		out[i] = ip[i] | ^mask[i]
	}
	return out
}

// peerIP returns the address to reach a peer at. A peer on this machine is
// heard from every local adapter in turn, so it is pinned to loopback.
func peerIP(ip net.IP) string {
	if ip.IsLoopback() {
		return "127.0.0.1"
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
			return "127.0.0.1"
		}
	}
	return ip.String()
}
