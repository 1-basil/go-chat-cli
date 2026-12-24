package main

import (
	"cmp"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

// Peer is a user discovered on the LAN.
type Peer struct {
	Username string
	IP       string
	Port     string
	LastSeen time.Time
}

// Addr returns the peer's TCP address.
func (p Peer) Addr() string { return net.JoinHostPort(p.IP, p.Port) }

// PeerTable is a thread-safe registry of peers, keyed by case-insensitive name.
type PeerTable struct {
	mu    sync.RWMutex
	peers map[string]Peer
}

// NewPeerTable creates an empty peer table.
func NewPeerTable() *PeerTable {
	return &PeerTable{peers: make(map[string]Peer)}
}

// Set adds or refreshes a peer and reports whether it is new.
func (pt *PeerTable) Set(username, ip, port string) (isNew bool) {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	key := strings.ToLower(username)
	_, known := pt.peers[key]
	pt.peers[key] = Peer{Username: username, IP: ip, Port: port, LastSeen: time.Now()}
	return !known
}

// Get looks up a peer by username.
func (pt *PeerTable) Get(username string) (Peer, bool) {
	pt.mu.RLock()
	defer pt.mu.RUnlock()
	p, ok := pt.peers[strings.ToLower(username)]
	return p, ok
}

// Remove drops a peer if it is registered with the given address.
func (pt *PeerTable) Remove(username, ip, port string) bool {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	key := strings.ToLower(username)
	if p, ok := pt.peers[key]; !ok || p.IP != ip || p.Port != port {
		return false
	}
	delete(pt.peers, key)
	return true
}

// All returns a snapshot of all peers, sorted by name.
func (pt *PeerTable) All() []Peer {
	pt.mu.RLock()
	defer pt.mu.RUnlock()
	result := make([]Peer, 0, len(pt.peers))
	for _, p := range pt.peers {
		result = append(result, p)
	}
	slices.SortFunc(result, func(a, b Peer) int {
		return cmp.Compare(strings.ToLower(a.Username), strings.ToLower(b.Username))
	})
	return result
}

// Cleanup removes and returns peers not seen for maxAge.
func (pt *PeerTable) Cleanup(maxAge time.Duration) []Peer {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	var removed []Peer
	for key, p := range pt.peers {
		if time.Since(p.LastSeen) > maxAge {
			delete(pt.peers, key)
			removed = append(removed, p)
		}
	}
	return removed
}
