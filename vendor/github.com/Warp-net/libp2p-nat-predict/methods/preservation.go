// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The port-preserving symmetric NAT extension of
// Teredo (RFC 6081 §5.4): at qualification, compare the mapped port with the
// local one; if the NAT keeps it, open a fresh random local port for every
// peer and tell the peer that port, the one candidate it needs. Takeda (2003,
// §6.4) mentions the same NAT as an exception that needs no prediction.

package methods

import (
	"context"
	"math/rand/v2"

	"github.com/Warp-net/libp2p-nat-predict"
)

// preservation predicts that the external port equals the local one.
type preservation struct {
	rng natpredict.PortRange
}

func NewPreservation(rng natpredict.PortRange) natpredict.Method { return &preservation{rng: rng} }

func (*preservation) Name() string                  { return string(natpredict.ClassPreserving) }
func (*preservation) Class() natpredict.Class       { return natpredict.ClassPreserving }
func (*preservation) Update(natpredict.Observation) {}
func (*preservation) Reset()                        {}

// Density needs no history: one mapping that kept its port is evidence.
func (m *preservation) Density(o natpredict.Observation) float64 {
	if o.LocalPort == 0 {
		return uniform(m.rng)
	}
	if o.ExtPort == o.LocalPort {
		return 1
	}
	return 0
}

func (m *preservation) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if k < 1 || !m.rng.Contains(q.LocalPort) {
		return nil
	}
	return []natpredict.Candidate{{Port: q.LocalPort, Score: 1}}
}

// QualifyPreservation probes dst from s and reports whether the NAT kept the local port.
func QualifyPreservation(ctx context.Context, s natpredict.Socket, dst string) (bool, natpredict.Observation, error) {
	o, err := s.Probe(ctx, dst)
	if err != nil {
		return false, o, err
	}
	return o.ExtPort == s.LocalPort(), o, nil
}

// RandomPort opens a fresh random local port for one peer. On a
// port-preserving NAT it is also the external port the peer should send to.
// It retries ports that are taken, up to tries times.
func RandomPort(ctx context.Context, open natpredict.Opener, r *rand.Rand, rng natpredict.PortRange, tries int) (natpredict.Socket, error) {
	var err error
	for range max(tries, 1) {
		var s natpredict.Socket
		if s, err = open(ctx, rng.Lo+r.IntN(rng.Size())); err == nil {
			return s, nil
		}
	}
	return nil, err
}

// PreservationResult is one preservation check.
type PreservationResult struct {
	Preserved   bool
	Observation natpredict.Observation
}

// ProbePreservation binds want, probes dst from it and reports whether the NAT kept the
// port. The socket is closed before ProbePreservation returns.
func ProbePreservation(ctx context.Context, open natpredict.Opener, want int, dst string) (PreservationResult, error) {
	s, err := open(ctx, want)
	if err != nil {
		return PreservationResult{}, err
	}
	defer func() { _ = s.Close() }()
	o, err := s.Probe(ctx, dst)
	if err != nil {
		return PreservationResult{}, err
	}
	return PreservationResult{Preserved: o.ExtPort == want && s.LocalPort() == want, Observation: o}, nil
}
