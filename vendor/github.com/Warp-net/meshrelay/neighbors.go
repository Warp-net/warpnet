// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"sync"
	"time"

	"github.com/Warp-net/meshrelay/p2p"
)

// Neighbor is a Warpnet node heard on the radio.
type Neighbor struct {
	ID       p2p.PeerID
	NodeNum  uint32
	Hops     int
	LastSeen time.Time
}

// neighbors is filled from HELLO and PUNCH_REQ: it maps a peer to the board
// that answers for it.
type neighbors struct {
	mx      sync.Mutex
	ttl     time.Duration
	byPeer  map[p2p.PeerID]Neighbor
	waiters map[p2p.PeerID]map[chan struct{}]struct{}
}

func newNeighbors(ttl time.Duration) *neighbors {
	return &neighbors{
		ttl:     ttl,
		byPeer:  make(map[p2p.PeerID]Neighbor),
		waiters: make(map[p2p.PeerID]map[chan struct{}]struct{}),
	}
}

// upsert records that id was heard from nodeNum and reports whether id was
// unknown or forgotten before.
func (n *neighbors) upsert(id p2p.PeerID, nodeNum uint32, hops int, now time.Time) bool {
	n.mx.Lock()
	defer n.mx.Unlock()

	old, ok := n.byPeer[id]
	isNew := !ok || now.Sub(old.LastSeen) > n.ttl
	n.byPeer[id] = Neighbor{ID: id, NodeNum: nodeNum, Hops: hops, LastSeen: now}
	for ch := range n.waiters[id] {
		close(ch)
	}
	delete(n.waiters, id)
	return isNew
}

func (n *neighbors) get(id p2p.PeerID, now time.Time) (Neighbor, bool) {
	n.mx.Lock()
	defer n.mx.Unlock()

	nb, ok := n.byPeer[id]
	if !ok || now.Sub(nb.LastSeen) > n.ttl {
		return Neighbor{}, false
	}
	return nb, true
}

// wait returns a channel closed when id is heard next.
func (n *neighbors) wait(id p2p.PeerID) (<-chan struct{}, func()) {
	n.mx.Lock()
	defer n.mx.Unlock()

	ch := make(chan struct{})
	set, ok := n.waiters[id]
	if !ok {
		set = make(map[chan struct{}]struct{})
		n.waiters[id] = set
	}
	set[ch] = struct{}{}
	return ch, func() {
		n.mx.Lock()
		defer n.mx.Unlock()
		if set, ok := n.waiters[id]; ok {
			delete(set, ch)
			if len(set) == 0 {
				delete(n.waiters, id)
			}
		}
	}
}

func (n *neighbors) list(now time.Time) []Neighbor {
	n.mx.Lock()
	defer n.mx.Unlock()

	out := make([]Neighbor, 0, len(n.byPeer))
	for _, nb := range n.byPeer {
		if now.Sub(nb.LastSeen) <= n.ttl {
			out = append(out, nb)
		}
	}
	return out
}

func (n *neighbors) expire(now time.Time) {
	n.mx.Lock()
	defer n.mx.Unlock()

	for id, nb := range n.byPeer {
		if now.Sub(nb.LastSeen) > n.ttl {
			delete(n.byPeer, id)
		}
	}
}

// limiter lets one event per key through within every.
type limiter[K comparable] struct {
	mx    sync.Mutex
	every time.Duration
	last  map[K]time.Time
}

func newLimiter[K comparable](every time.Duration) *limiter[K] {
	return &limiter[K]{every: every, last: make(map[K]time.Time)}
}

func (l *limiter[K]) allow(k K, now time.Time) bool {
	l.mx.Lock()
	defer l.mx.Unlock()

	if last, ok := l.last[k]; ok && now.Sub(last) < l.every {
		return false
	}
	l.last[k] = now
	return true
}

func (l *limiter[K]) expire(now time.Time) {
	l.mx.Lock()
	defer l.mx.Unlock()

	for k, last := range l.last {
		if now.Sub(last) >= l.every {
			delete(l.last, k)
		}
	}
}
