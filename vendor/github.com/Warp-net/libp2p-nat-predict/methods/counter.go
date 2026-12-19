// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The counter model with foreign traffic (Klinec and
// Matyáš, SIN 2014, as restated by Kumar, Research Square 2025): the NAT
// hands out ports from one counter, and other hosts behind it take ports in
// between, so
//
//	C_i = C_{i−1} + 1 + X_i,  X_i ~ poisson(λ·T)
//
// for mappings T apart. λ is the rate of foreign allocations; the expected
// port is the last one plus 1 + λ·T.
//
// The original paper was not available; the model and the expected-value
// and baby-step giant-step rules follow the restatement.

package methods

import (
	"math"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

const (
	counterWindow = 16 // gaps the rate is estimated over
)

type counterGap struct {
	foreign int
	dt      float64
}

// counter estimates λ by maximum likelihood over the last gaps, foreign
// allocations over time, and scores the next port by the poisson law.
type counter struct {
	rng   natpredict.PortRange
	last  int
	lastT time.Time
	have  bool
	gaps  []counterGap
}

func NewCounter(rng natpredict.PortRange) natpredict.Method { return &counter{rng: rng} }

func (*counter) Name() string            { return "counter" }
func (*counter) Class() natpredict.Class { return natpredict.ClassSequential }

func (m *counter) Reset() {
	m.have = false
	m.gaps = m.gaps[:0]
}

// rate is λ̂: foreign allocations per second.
func (m *counter) rate() float64 {
	var k, t float64
	for _, g := range m.gaps {
		k, t = k+float64(g.foreign), t+g.dt
	}
	if t <= 0 {
		return 0
	}
	return k / t
}

func (m *counter) foreign(port int) (int, bool) {
	d := m.rng.Delta(m.last, port)
	if d == 0 || d-1 > maxForeign {
		return 0, false
	}
	return d - 1, true
}

func (m *counter) Update(o natpredict.Observation) {
	if m.have {
		if j, ok := m.foreign(o.ExtPort); ok {
			m.gaps = append(m.gaps, counterGap{foreign: j, dt: seconds(o.Time.Sub(m.lastT))})
			if len(m.gaps) > counterWindow {
				m.gaps = m.gaps[len(m.gaps)-counterWindow:]
			}
		}
	}
	m.last, m.lastT, m.have = o.ExtPort, o.Time, true
}

func (m *counter) Density(o natpredict.Observation) float64 {
	if !m.have {
		return uniform(m.rng)
	}
	j, ok := m.foreign(o.ExtPort)
	if !ok {
		return 0
	}
	return poissonPMF(j, m.rate()*seconds(o.Time.Sub(m.lastT)))
}

// Candidates rank last+1+j by the poisson probability of j.
func (m *counter) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if !m.have || k < 1 {
		return nil
	}
	mu := m.rate() * seconds(q.Time.Sub(m.lastT))
	limit := min(maxForeign, int(mu+10*math.Sqrt(mu))+k)
	cands := make([]natpredict.Candidate, 0, limit+1)
	for j := 0; j <= limit; j++ {
		cands = append(cands, natpredict.Candidate{Port: m.rng.Add(m.last, j+1), Score: poissonPMF(j, mu)})
	}
	return topK(cands, k)
}

// ExpectedOffset is the expected distance from the last observed port to the
// mapping of our s-th packet, when the packets go out T apart after a silent
// period ts: λ·ts + s·(1 + λ·T).
func ExpectedOffset(lambda float64, T, ts time.Duration, s int) float64 {
	return lambda*ts.Seconds() + float64(s)*(1+lambda*T.Seconds())
}

// BabyStepGiantStep is the offset each side targets in round s when both
// NATs are counters: one side steps by one, the other by two, so the two
// walks meet.
func BabyStepGiantStep(s int) (baby, giant int) {
	return s, 2 * s
}
