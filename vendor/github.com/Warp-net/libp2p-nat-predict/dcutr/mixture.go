// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The Bayesian mixture that weighs the prediction methods against each other:
// its weights follow the likelihood of every mapping.

package dcutr

import (
	"math"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/methods"
)

const (
	// defaultEpsilon is the share of uniform noise in every method, so a
	// single odd port never zeroes a weight.
	defaultEpsilon = 0.02
	// logFloor keeps every weight above e^-14, so a method can recover
	// when the NAT changes behaviour.
	logFloor  = -14.0
	minWeight = 1e-4
)

// mixture is the Bayesian mixture of prediction methods.
type mixture struct {
	methods []natpredict.Method
	logW    []float64

	rng      natpredict.PortRange
	eps      float64
	logPrior []float64
	ll       []float64
	logClass map[natpredict.Class]float64
}

func newMixture(rng natpredict.PortRange, eps float64, ms []natpredict.Method, prior map[natpredict.Class]float64) *mixture {
	m := &mixture{
		methods:  ms,
		logW:     make([]float64, len(ms)),
		rng:      rng,
		eps:      eps,
		logPrior: make([]float64, len(ms)),
		ll:       make([]float64, len(ms)),
	}
	m.setPrior(prior)
	return m
}

// setPrior spreads every class weight evenly over its methods. Classes
// missing from prior get a small weight, never zero.
func (m *mixture) setPrior(prior map[natpredict.Class]float64) {
	perClass := map[natpredict.Class]int{}
	for _, h := range m.methods {
		perClass[h.Class()]++
	}
	m.logClass = map[natpredict.Class]float64{}
	for i, h := range m.methods {
		w := max(prior[h.Class()], minWeight)
		m.logClass[h.Class()] = math.Log(w)
		m.logPrior[i] = math.Log(w / float64(perClass[h.Class()]))
	}
	m.normalize()
}

// observe weighs every method by the likelihood of o, then updates them.
func (m *mixture) observe(o natpredict.Observation) {
	for i, h := range m.methods {
		m.ll[i] += math.Log(m.methodProb(h, o))
	}
	m.normalize()
	for _, h := range m.methods {
		h.Update(o)
	}
}

// reset returns the weights to the prior and clears every method.
func (m *mixture) reset() {
	clear(m.ll)
	for _, h := range m.methods {
		h.Reset()
	}
	m.normalize()
}

// prob is the mixture probability of o.ExtPort.
func (m *mixture) prob(o natpredict.Observation) float64 {
	var p float64
	for i, h := range m.methods {
		p += math.Exp(m.logW[i]) * m.methodProb(h, o)
	}
	return p
}

// candidates ranks the union of the candidates of every weighty method by
// mixture probability.
func (m *mixture) candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if k < 1 {
		return nil
	}
	seen := map[int]struct{}{}
	var ports []int
	add := func(h natpredict.Method) {
		for _, c := range h.Candidates(q, k) {
			if _, ok := seen[c.Port]; !ok {
				seen[c.Port] = struct{}{}
				ports = append(ports, c.Port)
			}
		}
	}
	for i, h := range m.methods {
		if math.Exp(m.logW[i]) >= minWeight {
			add(h)
		}
	}
	if len(ports) < k {
		add(methods.NewBirthday(m.rng))
	}
	cands := make([]natpredict.Candidate, len(ports))
	for i, p := range ports {
		o := q
		o.ExtPort = p
		cands[i] = natpredict.Candidate{Port: p, Score: m.prob(o)}
	}
	return topK(cands, k)
}

func (m *mixture) weights() map[string]float64 {
	w := make(map[string]float64, len(m.methods))
	for i, h := range m.methods {
		w[h.Name()] = math.Exp(m.logW[i])
	}
	return w
}

// classWeights is the posterior of every class, scored by its best method:
// a class does not gain or lose weight by how many methods implement it.
func (m *mixture) classWeights() map[natpredict.Class]float64 {
	score := map[natpredict.Class]float64{}
	for i, h := range m.methods {
		c := h.Class()
		lp, ok := m.logClass[c]
		if !ok {
			lp = math.Log(minWeight)
		}
		if v, seen := score[c]; !seen || lp+m.ll[i] > v {
			score[c] = lp + m.ll[i]
		}
	}
	maxS := math.Inf(-1)
	for _, v := range score {
		maxS = max(maxS, v)
	}
	var sum float64
	for _, v := range score {
		sum += math.Exp(v - maxS)
	}
	w := make(map[natpredict.Class]float64, len(score))
	for c, v := range score {
		w[c] = math.Exp(v-maxS) / sum
	}
	return w
}

// class is the class with the largest total weight.
func (m *mixture) class() (natpredict.Class, float64) {
	best, bestW := natpredict.ClassUnknown, 0.0
	for c, w := range m.classWeights() {
		if w > bestW || (w == bestW && c < best) {
			best, bestW = c, w
		}
	}
	return best, bestW
}

func (m *mixture) methodProb(h natpredict.Method, o natpredict.Observation) float64 {
	return (1-m.eps)*h.Density(o) + m.eps/float64(m.rng.Size())
}

func (m *mixture) normalize() {
	for range 2 {
		maxW := math.Inf(-1)
		for i := range m.logW {
			m.logW[i] = m.logPrior[i] + m.ll[i]
			maxW = max(maxW, m.logW[i])
		}
		var sum float64
		for _, w := range m.logW {
			sum += math.Exp(w - maxW)
		}
		norm := maxW + math.Log(sum)
		floored := false
		for i := range m.logW {
			m.logW[i] -= norm
			if m.logW[i] < logFloor {
				m.ll[i] += logFloor - m.logW[i]
				floored = true
			}
		}
		if !floored {
			return
		}
	}
}
