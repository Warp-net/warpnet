// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The poisson network traffic model (NTM) of Huang, Wang,
// Fu, Zhang, He and Liu (ICCIA 2019): other hosts behind the NAT open
// connections as a poisson process of rate λ, so the next port of a counter
// is last + step·(1 + j) with j ~ poisson(λ·Δt). EVM and PSM are the paper's
// two predictors; poisson is a Bayesian form of the same model.

package methods

import (
	"fmt"
	"math"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

// Prior of λ: a Gamma(shape, rate) with the mean of one foreign allocation
// per second.
const (
	priorShape = 0.5
	priorRate  = 0.5 // seconds
	forget     = 0.9
)

// poisson is the Bayesian form of the poisson model: λ has a Gamma posterior
// updated online from the gaps between mappings, with forgetting, so the
// count of foreign allocations in Δt is negative binomial rather than
// poisson with a point estimate. That keeps a stale prognosis honest.
type poisson struct {
	rng   natpredict.PortRange
	step  int
	last  int
	lastT time.Time
	have  bool
	sumK  float64 // discounted foreign allocations
	sumT  float64 // discounted seconds
}

func NewPoisson(rng natpredict.PortRange, step int) natpredict.Method {
	return &poisson{rng: rng, step: max(step, 1)}
}

func (m *poisson) Name() string { return fmt.Sprintf("poisson+%d", m.step) }

func (m *poisson) Class() natpredict.Class {
	if m.step == 2 {
		return natpredict.ClassParity
	}
	return natpredict.ClassSequential
}

func (m *poisson) Reset() { *m = poisson{rng: m.rng, step: m.step} }

// PoissonRate is the posterior mean of λ, foreign allocations per second.
func (m *poisson) Rate() float64 {
	a, b := m.posterior()
	return a / b
}

func (m *poisson) posterior() (float64, float64) {
	return priorShape + m.sumK, priorRate + m.sumT
}

// foreign is the number of allocations between last and port.
func (m *poisson) foreign(port int) (int, bool) {
	d := m.rng.Delta(m.last, port)
	if d == 0 || d%m.step != 0 {
		return 0, false
	}
	return d/m.step - 1, true
}

func (m *poisson) Density(o natpredict.Observation) float64 {
	if !m.have {
		return uniform(m.rng)
	}
	j, ok := m.foreign(o.ExtPort)
	if !ok {
		return 0
	}
	a, b := m.posterior()
	return negBin(j, a, b, seconds(o.Time.Sub(m.lastT)))
}

func (m *poisson) Update(o natpredict.Observation) {
	if m.have {
		if j, ok := m.foreign(o.ExtPort); ok && j <= maxForeign {
			m.sumK = forget*m.sumK + float64(j)
			m.sumT = forget*m.sumT + seconds(o.Time.Sub(m.lastT))
		}
	}
	m.last, m.lastT, m.have = o.ExtPort, o.Time, true
}

func (m *poisson) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if !m.have || k < 1 {
		return nil
	}
	a, b := m.posterior()
	dt := seconds(q.Time.Sub(m.lastT))
	mean := a / b * dt
	limit := min(maxForeign, int(mean+10*math.Sqrt(mean*(1+dt/b))+float64(k)))
	cands := make([]natpredict.Candidate, 0, limit+1)
	for j := 0; j <= limit; j++ {
		cands = append(cands, natpredict.Candidate{
			Port:  m.rng.Add(m.last, m.step*(j+1)),
			Score: negBin(j, a, b, dt),
		})
	}
	return topK(cands, k)
}
