// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"time"

	"github.com/Warp-net/meshrelay/p2p"
	"github.com/Warp-net/meshrelay/wire"
)

// EventTracer receives every step of discovery and punching, in the manner
// of holepunch.EventTracer: logs, metrics and radio delay measurements hang
// off it.
type EventTracer interface {
	Trace(*Event)
}

type Event struct {
	Time   time.Time
	Remote p2p.PeerID // empty when not known yet
	Evt    any
}

type Role string

const (
	RoleInitiator Role = "initiator"
	RoleResponder Role = "responder"
)

type HelloSentEvt struct {
	To uint32 // BroadcastAddr for the periodic one
}

type PeerFoundEvt struct {
	NodeNum uint32
	Hops    int
}

type WhoHasSentEvt struct{}

type PunchRequestSentEvt struct {
	Session wire.SessionID
	Attempt int
	At      time.Time
}

type PunchRequestReceivedEvt struct {
	Session wire.SessionID
	At      time.Time
}

// PunchAckEvt is where the radio delay is measured: RTT is from sending
// PUNCH_REQ to receiving PUNCH_ACK.
type PunchAckEvt struct {
	Session wire.SessionID
	RTT     time.Duration
	At      time.Time
}

type PunchNackEvt struct {
	Session wire.SessionID
	Reason  wire.Reason
	Sent    bool // true when this node refused
}

type PunchStartEvt struct {
	Session wire.SessionID
	Role    Role
	// Late is how far after T the dial actually started.
	Late  time.Duration
	Addrs []string
}

type PunchEndEvt struct {
	Session wire.SessionID
	Role    Role
	Success bool
	Elapsed time.Duration
	Error   string
}

// BadMessageEvt reports messages that fail checks: a bad signature, a replay,
// a forbidden address. They are the input for peer rating.
type BadMessageEvt struct {
	From   uint32
	Reason string
}
