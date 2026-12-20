// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package relay

import (
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// PeerTraffic is one client's server-side traffic counters and activity timestamp.
type PeerTraffic struct {
	Name     string `json:"name"`
	Up       uint64 `json:"up"`
	Down     uint64 `json:"down"`
	LastSeen int64  `json:"last_seen"`
	Online   bool   `json:"online"`
}

// ServerTrafficSnapshot is the JSON payload exposed by the local server stats endpoint.
type ServerTrafficSnapshot struct {
	TotalUp   uint64        `json:"total_up"`
	TotalDown uint64        `json:"total_down"`
	Peers     []PeerTraffic `json:"peers"`
}

type peerCounter struct {
	up       atomic.Uint64
	down     atomic.Uint64
	lastSeen atomic.Int64
}

// TrafficTracker records per-peer upload/download bytes and online status on a server.
type TrafficTracker struct {
	mu          sync.RWMutex
	peers       map[string]*peerCounter
	totalUp     atomic.Uint64
	totalDown   atomic.Uint64
	onlineGrace time.Duration
}

// NewTrafficTracker initializes a tracker, pre-seeding known peer names so idle
// peers still appear in snapshots.
func NewTrafficTracker(peerNames ...string) *TrafficTracker {
	t := &TrafficTracker{
		peers:       make(map[string]*peerCounter, len(peerNames)),
		onlineGrace: 60 * time.Second,
	}
	for _, name := range peerNames {
		if name != "" {
			t.peers[name] = &peerCounter{}
		}
	}
	return t
}

func (t *TrafficTracker) peer(name string) *peerCounter {
	if t == nil {
		return nil
	}
	if name == "" {
		name = "_shared"
	}
	t.mu.RLock()
	c := t.peers[name]
	t.mu.RUnlock()
	if c != nil {
		return c
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if c = t.peers[name]; c == nil {
		c = &peerCounter{}
		t.peers[name] = c
	}
	return c
}

// AddUp records n uploaded bytes (client -> server/target) for peer name.
func (t *TrafficTracker) AddUp(name string, n uint64) {
	if t == nil || n == 0 {
		return
	}
	t.totalUp.Add(n)
	c := t.peer(name)
	c.up.Add(n)
	c.lastSeen.Store(time.Now().Unix())
}

// AddDown records n downloaded bytes (server/target -> client) for peer name.
func (t *TrafficTracker) AddDown(name string, n uint64) {
	if t == nil || n == 0 {
		return
	}
	t.totalDown.Add(n)
	c := t.peer(name)
	c.down.Add(n)
	c.lastSeen.Store(time.Now().Unix())
}

// Touch marks peer name as recently active without changing byte counters.
func (t *TrafficTracker) Touch(name string) {
	if t == nil {
		return
	}
	t.peer(name).lastSeen.Store(time.Now().Unix())
}

// Snapshot returns traffic totals and per-peer counters. When reset is true,
// byte counters are atomically swapped to zero so callers receive exact deltas.
func (t *TrafficTracker) Snapshot(reset bool) ServerTrafficSnapshot {
	if t == nil {
		return ServerTrafficSnapshot{}
	}
	now := time.Now().Unix()
	grace := int64(t.onlineGrace / time.Second)
	if grace <= 0 {
		grace = 60
	}

	var totalUp, totalDown uint64
	if reset {
		totalUp = t.totalUp.Swap(0)
		totalDown = t.totalDown.Swap(0)
	} else {
		totalUp = t.totalUp.Load()
		totalDown = t.totalDown.Load()
	}

	t.mu.RLock()
	names := make([]string, 0, len(t.peers))
	for name := range t.peers {
		names = append(names, name)
	}
	sort.Strings(names)
	peers := make([]PeerTraffic, 0, len(names))
	for _, name := range names {
		c := t.peers[name]
		var up, down uint64
		if reset {
			up = c.up.Swap(0)
			down = c.down.Swap(0)
		} else {
			up = c.up.Load()
			down = c.down.Load()
		}
		ls := c.lastSeen.Load()
		peers = append(peers, PeerTraffic{
			Name:     name,
			Up:       up,
			Down:     down,
			LastSeen: ls,
			Online:   ls > 0 && (now-ls) <= grace,
		})
	}
	t.mu.RUnlock()

	return ServerTrafficSnapshot{
		TotalUp:   totalUp,
		TotalDown: totalDown,
		Peers:     peers,
	}
}

func keyName(k *serverKey) string {
	if k == nil {
		return ""
	}
	return k.name
}

type trafficCountingWriter struct {
	w  io.Writer
	on func(uint64)
}

func (c trafficCountingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 && c.on != nil {
		c.on(uint64(n))
	}
	return n, err
}
