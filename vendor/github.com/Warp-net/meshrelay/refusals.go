// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"sync"
	"time"

	"github.com/Warp-net/meshrelay/p2p"
)

const (
	backoffBase = time.Minute
	backoffMax  = time.Hour
	maxRefused  = 1024
)

// RadioRefusals decides with whom the node punches, after the manner of
// ReservationRefusals of the relay: a backoff after failed sessions and a
// block list. One active session per peer is kept by the service itself.
type RadioRefusals struct {
	mx      sync.Mutex
	backoff map[p2p.PeerID]backoffState
	blocked map[p2p.PeerID]time.Time
	now     func() time.Time
}

type backoffState struct {
	fails int
	until time.Time
}

func NewRadioRefusals() *RadioRefusals {
	return &RadioRefusals{
		backoff: make(map[p2p.PeerID]backoffState),
		blocked: make(map[p2p.PeerID]time.Time),
		now:     time.Now,
	}
}

// AllowSession tells whether this node may start a session with p.
func (r *RadioRefusals) AllowSession(p p2p.PeerID) bool {
	r.mx.Lock()
	defer r.mx.Unlock()

	now := r.now()
	if r.isBlocked(p, now) {
		return false
	}
	b, ok := r.backoff[p]
	return !ok || now.After(b.until)
}

// Blocked tells whether requests from p must be refused.
func (r *RadioRefusals) Blocked(p p2p.PeerID) bool {
	r.mx.Lock()
	defer r.mx.Unlock()
	return r.isBlocked(p, r.now())
}

// Refuse blocks p for ttl in both directions.
func (r *RadioRefusals) Refuse(p p2p.PeerID, ttl time.Duration) {
	r.mx.Lock()
	defer r.mx.Unlock()

	now := r.now()
	if _, ok := r.blocked[p]; !ok && len(r.blocked) >= maxRefused {
		r.dropExpired(now)
		if len(r.blocked) >= maxRefused {
			return
		}
	}
	r.blocked[p] = now.Add(ttl)
}

// Failed doubles the backoff for p, from a minute up to an hour.
func (r *RadioRefusals) Failed(p p2p.PeerID) {
	r.mx.Lock()
	defer r.mx.Unlock()

	b := r.backoff[p]
	b.fails++
	d := backoffBase << min(b.fails-1, 6)
	b.until = r.now().Add(min(d, backoffMax))
	r.backoff[p] = b
}

func (r *RadioRefusals) Succeeded(p p2p.PeerID) {
	r.mx.Lock()
	defer r.mx.Unlock()
	delete(r.backoff, p)
}

func (r *RadioRefusals) isBlocked(p p2p.PeerID, now time.Time) bool {
	expiry, ok := r.blocked[p]
	if ok && now.After(expiry) {
		delete(r.blocked, p)
		return false
	}
	return ok
}

func (r *RadioRefusals) dropExpired(now time.Time) {
	for p, expiry := range r.blocked {
		if now.After(expiry) {
			delete(r.blocked, p)
		}
	}
	for p, b := range r.backoff {
		if now.After(b.until.Add(backoffMax)) {
			delete(r.backoff, p)
		}
	}
}
