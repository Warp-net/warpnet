// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The NAT port mapping model of Yao, Hwang and Yeh
// ("Mathematical Model of NAT Port Mapping", AASRI Procedia 8, 2014): most
// NATs are linear with slope 1, the rest follow an N-order jump function, N
// parallel lines with one slope, x[n] = M·n + B[n mod N]. The differences of
// consecutive ports then repeat with period N, and a first-order jump
// function is the linear model. Fitting order N takes 2N ports.
//
// The paper's full text was not available; the formula is reconstructed from
// its abstract and figures: N parallel auxiliary lines, a mod over their
// intercepts B[n], 2N points to fit, and the second-order example with
// differences {+12, −4}.

package methods

import (
	"github.com/Warp-net/libp2p-nat-predict"
)

const (
	// JumpMaxOrder is the highest N tried.
	JumpMaxOrder = 4
	// JumpSpread is the probability that the next mapping is one more step
	// along the cycle: someone else took the port in between.
	JumpSpread  = 0.3
	jumpHistory = 4 * JumpMaxOrder
)

// jump fits the smallest order whose differences repeat and follows the
// cycle.
type jump struct {
	rng   natpredict.PortRange
	ports []int
	order int
}

func NewJump(rng natpredict.PortRange) natpredict.Method { return &jump{rng: rng} }

func (*jump) Name() string { return "jump" }

func (m *jump) Class() natpredict.Class {
	if m.order == 1 && len(m.ports) > 1 && abs(m.diff(len(m.ports)-2)) == 2 {
		return natpredict.ClassParity
	}
	return natpredict.ClassSequential
}

func (m *jump) Reset() { m.ports, m.order = m.ports[:0], 0 }

func (m *jump) Update(o natpredict.Observation) {
	m.ports = append(m.ports, o.ExtPort)
	if len(m.ports) > jumpHistory {
		m.ports = m.ports[len(m.ports)-jumpHistory:]
	}
	m.order = m.fit()
}

// diff is the difference between port i and port i+1.
func (m *jump) diff(i int) int {
	return m.rng.Signed(m.ports[i], m.ports[i+1])
}

// fit is the smallest N whose last differences repeat with period N, with at
// least 2N ports behind it.
func (m *jump) fit() int {
	d := len(m.ports) - 1
	for n := 1; n <= JumpMaxOrder && 2*n <= len(m.ports); n++ {
		ok := d > n
		for k := d - 1; ok && k >= n; k-- {
			ok = m.diff(k) == m.diff(k-n) && m.diff(k) != 0
		}
		if ok {
			return n
		}
	}
	return 0
}

// next is the difference i steps after the last port.
func (m *jump) next(i int) int {
	d := len(m.ports) - 1
	return m.diff(d - m.order + i%m.order)
}

// Density before a fit is uniform over the orders not yet tested: every order
// the ports already ruled out takes its share away, so a NAT without any
// order stops looking like a jump function that is still warming up.
func (m *jump) Density(o natpredict.Observation) float64 {
	if m.order == 0 {
		open := 0
		for n := 1; n <= JumpMaxOrder; n++ {
			if 2*n > len(m.ports) {
				open++
			}
		}
		return uniform(m.rng) * float64(open) / JumpMaxOrder
	}
	for i, c := range m.walk(jumpMaxSteps) {
		if c == o.ExtPort {
			return geometric(i, JumpSpread)
		}
	}
	return 0
}

func (m *jump) Candidates(_ natpredict.Observation, k int) []natpredict.Candidate {
	if m.order == 0 || k < 1 {
		return nil
	}
	ports := m.walk(k)
	cands := make([]natpredict.Candidate, len(ports))
	for i, p := range ports {
		cands[i] = natpredict.Candidate{Port: p, Score: geometric(i, JumpSpread)}
	}
	return cands
}

const jumpMaxSteps = 64

// walk follows the cycle from the last port for k steps.
func (m *jump) walk(k int) []int {
	ports := make([]int, 0, k)
	p := m.ports[len(m.ports)-1]
	for i := range k {
		p = m.rng.Add(p, m.next(i))
		ports = append(ports, p)
	}
	return ports
}
