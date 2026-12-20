// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package methods

import (
	"github.com/Warp-net/libp2p-nat-predict"
)

// Endpoint-independent mapping (RFC 4787): one external port for every
// destination. It is no prediction method, but without it a non-symmetric NAT
// would pass for a counter that stands still.

type independent struct {
	rng  natpredict.PortRange
	last int
}

// NewIndependent is endpoint-independent mapping.
func NewIndependent(rng natpredict.PortRange) natpredict.Method { return &independent{rng: rng} }

func (*independent) Name() string            { return string(natpredict.ClassIndependent) }
func (*independent) Class() natpredict.Class { return natpredict.ClassIndependent }
func (m *independent) Reset()                { m.last = 0 }
func (m *independent) Update(o natpredict.Observation) {
	m.last = o.ExtPort
}

func (m *independent) Density(o natpredict.Observation) float64 {
	if m.last == 0 {
		return uniform(m.rng)
	}
	if o.ExtPort == m.last {
		return 1
	}
	return 0
}

func (m *independent) Candidates(_ natpredict.Observation, k int) []natpredict.Candidate {
	if k < 1 || m.last == 0 {
		return nil
	}
	return []natpredict.Candidate{{Port: m.last, Score: 1}}
}
