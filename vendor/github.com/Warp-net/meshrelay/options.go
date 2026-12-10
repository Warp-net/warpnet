// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"time"

	"github.com/Warp-net/meshrelay/core"
	"github.com/Warp-net/meshrelay/p2p"
)

// Timings are the starting values of the design; they are meant to be tuned
// in field tests.
type Timings struct {
	// HELLO schedule.
	StartupJitter time.Duration // one HELLO at a random moment within it after start
	BeaconJitter  float64       // the periodic HELLO moves by ± this share of the interval
	ReplyJitter   time.Duration // a newcomer gets our HELLO at a random moment within it
	ReplyEvery    time.Duration // at most one direct HELLO per board within it
	BusyRetry     time.Duration // broadcasts wait this long while the channel is busy

	// WHO_HAS.
	WhoHasEvery      time.Duration // at most one WHO_HAS per sought peer within it
	WhoHasReplyEvery time.Duration // at most one answer per asking board within it
	WhoHasWait       time.Duration // how long Punch waits for the answer

	NeighborTTL time.Duration

	// Punch sessions.
	Delta         time.Duration // lead time before T until the radio delay is measured
	MinDelta      time.Duration
	MaxDelta      time.Duration
	MinLead       time.Duration // the responder moves T when less than this is left
	ClockSkew     time.Duration
	PunchWindow   time.Duration
	Attempts      int
	ResponderIdle time.Duration // how long a responder waits for the next attempt
	MaxResponders int
}

func DefaultTimings() Timings {
	return Timings{
		StartupJitter: 5 * time.Minute,
		BeaconJitter:  0.2,
		ReplyJitter:   time.Minute,
		ReplyEvery:    6 * time.Hour,
		BusyRetry:     time.Minute,

		WhoHasEvery:      10 * time.Minute,
		WhoHasReplyEvery: 10 * time.Minute,
		WhoHasWait:       2 * time.Minute,

		NeighborTTL: 6 * time.Hour,

		Delta:         30 * time.Second,
		MinDelta:      5 * time.Second,
		MaxDelta:      2 * time.Minute,
		MinLead:       2 * time.Second,
		ClockSkew:     2 * time.Second,
		PunchWindow:   10 * time.Second,
		Attempts:      3,
		ResponderIdle: 3 * time.Minute,
		MaxResponders: 8,
	}
}

const (
	DefaultChannel        uint32 = 1
	DefaultBeaconInterval        = 3 * time.Hour
	// PoliteChannelUtil mirrors polite_channel_util_percent of the firmware.
	PoliteChannelUtil float32 = 25
)

type Option func(*meshRelayService)

func WithRefusals(r *RadioRefusals) Option {
	return func(s *meshRelayService) {
		if r != nil {
			s.refusals = r
		}
	}
}

// WithChannel sets the index of the secondary Warpnet channel for HELLO and
// WHO_HAS.
func WithChannel(index uint32) Option {
	return func(s *meshRelayService) { s.channel = index }
}

// WithHops limits retransmissions of HELLO and WHO_HAS; 0 keeps the board's.
func WithHops(n uint32) Option {
	return func(s *meshRelayService) { s.hops = n }
}

func WithBeaconInterval(d time.Duration) Option {
	return func(s *meshRelayService) {
		if d > 0 {
			s.beacon = d
		}
	}
}

func WithTimings(t Timings) Option {
	return func(s *meshRelayService) { s.timings = t }
}

func WithTracer(t EventTracer) Option {
	return func(s *meshRelayService) { s.tracer = t }
}

// WithAddrsFactory replaces the source of the node's own public addresses.
func WithAddrsFactory(f func() []p2p.Multiaddr) Option {
	return func(s *meshRelayService) { s.addrsFactory = f }
}

// WithPrivateAddrs lets loopback and private addresses through, both own and
// received. Only for tests and LAN experiments: on air it would let anyone
// point a node at a host inside its network.
func WithPrivateAddrs() Option {
	return func(s *meshRelayService) { s.allowPrivate = true }
}

// WithLogger sets the logger; none is set by default.
func WithLogger(l core.Logger) Option {
	return func(s *meshRelayService) {
		if l != nil {
			s.log = l
		}
	}
}
