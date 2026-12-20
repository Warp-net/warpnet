// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Port prediction followed by mass opening, "UDP multiple
// hole punching" (Wei, Yamada, Yoshida, Goto 2008; Tobe, Shimoda, Goto
// 2010): punch the predicted port first and, when that fails, open many
// mappings at once so the other side's guesses hit one of them.
//
// Two sides take part. The side behind the symmetric NAT opens many sockets
// towards the peer (MassOpen), so its NAT allocates a run of ports; the peer
// sends to the predicted ports in widening waves (Waves). The original papers
// were not available; secondary sources report about 1000 connections at
// once (WeiConnections). Keller et al. 2022 open 150 ports on the
// progressing side, Tailscale 256 sockets.

package methods

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

// Reported sizes of the opening side.
const (
	WeiConnections = 1000 // reported by Wagner (UZH, 2015) for Wei et al.
)

// Wave is the set of ports one attempt targets.
type Wave struct {
	Candidates []natpredict.Candidate
}

// Coverage is the probability that the wave holds the next port.
func (w Wave) Coverage() float64 {
	var c float64
	for _, cand := range w.Candidates {
		c += cand.Score
	}
	return c
}

// Schedule is the waves for one peer.
type Schedule struct {
	Peer    string
	Created time.Time
	Waves   []Wave
}

// Wave is the wave of an attempt; attempts past the last repeat it.
func (s Schedule) Wave(attempt int) Wave {
	if len(s.Waves) == 0 {
		return Wave{}
	}
	return s.Waves[min(max(attempt, 0), len(s.Waves)-1)]
}

// Planner turns a prognosis into waves.
type Planner interface {
	Plan(cands []natpredict.Candidate, peer string, now time.Time) Schedule
}

// Waves widens every attempt: the predicted ports first (top-4, then top-8),
// then the mass opening of SprayBudget ports.
type Waves struct {
	Sizes       []int
	SprayBudget int
}

func NewWaves(sprayBudget int) Waves {
	return Waves{Sizes: []int{4, 8}, SprayBudget: sprayBudget}
}

func (w Waves) sizes() []int {
	if len(w.Sizes) == 0 || w.SprayBudget > w.Sizes[len(w.Sizes)-1] {
		return append(slices.Clone(w.Sizes), w.SprayBudget)
	}
	return w.Sizes
}

// Max is the most candidates a wave can take.
func (w Waves) Max() int {
	s := w.sizes()
	return s[len(s)-1]
}

func (w Waves) Plan(cands []natpredict.Candidate, peer string, now time.Time) Schedule {
	s := Schedule{Peer: peer, Created: now}
	for _, size := range w.sizes() {
		s.Waves = append(s.Waves, Wave{Candidates: cands[:min(size, len(cands))]})
	}
	return s
}

var ErrNoSockets = errors.New("massopen: no socket could be opened")

// MassOpen is the opening side: n fresh sockets, each sending one probe to dst,
// so the NAT allocates n mappings towards the peer. The sockets stay open
// for the punch; the caller closes them. Observations are filled in when
// probe answers.
func MassOpen(ctx context.Context, open natpredict.Opener, n int, dst string) ([]natpredict.Socket, []natpredict.Observation, error) {
	sockets := make([]natpredict.Socket, 0, n)
	var obs []natpredict.Observation
	for range n {
		s, err := open(ctx, 0)
		if err != nil {
			continue
		}
		sockets = append(sockets, s)
		if o, err := s.Probe(ctx, dst); err == nil {
			obs = append(obs, o)
		}
	}
	if len(sockets) == 0 {
		return nil, nil, ErrNoSockets
	}
	return sockets, obs, nil
}
