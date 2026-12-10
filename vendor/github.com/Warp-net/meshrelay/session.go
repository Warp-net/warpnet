// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"context"
	crand "crypto/rand"
	"time"

	"github.com/Warp-net/meshrelay/p2p"
	"github.com/Warp-net/meshrelay/wire"
)

// session is all activity with one peer: at most one at a time. An initiator
// session turns into a responder when both sides start at once and the peer
// with the smaller ID wins.
type session struct {
	peer    p2p.PeerID
	role    Role // guarded by meshRelayService.mx
	counted bool // counted in meshRelayService.responders
	acks    chan ackIn
	reqs    chan reqIn
	done    chan struct{}
	err     error
	// cancelAttempt stops the punch in progress when the initiator has
	// given up on it and sent a new request. Guarded by meshRelayService.mx.
	cancelAttempt context.CancelFunc
}

type ackIn struct {
	session  wire.SessionID
	ack      *wire.PunchAck
	nack     *wire.PunchNack
	received time.Time
}

type reqIn struct {
	req   *wire.PunchReq
	addrs []p2p.Multiaddr
	from  uint32
}

func newSession(p p2p.PeerID, role Role) *session {
	return &session{
		peer: p,
		role: role,
		acks: make(chan ackIn, 1),
		reqs: make(chan reqIn, 1),
		done: make(chan struct{}),
	}
}

func (ss *session) wait(ctx context.Context) error {
	select {
	case <-ss.done:
		return ss.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func sleepUntil(ctx context.Context, at time.Time) bool {
	t := time.NewTimer(time.Until(at))
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func newSessionID() wire.SessionID {
	var id wire.SessionID
	_, _ = crand.Read(id[:])
	return id
}
