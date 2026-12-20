// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// linear port prediction (Takeda, "Symmetric NAT traversal
// using STUN", draft-takeda-symmetric-nat-traversal-00, 2003, §7.2 and §8.4).
//
// From one local port, send binding requests to the primary and the alternate
// address and port of a server: (Da,Dp), (Da,Cp), (Ca,Dp), (Ca,Cp). A NAT that
// changes the port at every request is port-sensitive, one that changes it
// only with the address is address-sensitive. Either way the change Δp
// repeats, and the next mapping is last + Δp; because that port may already
// be taken, last + 2Δp, last + 3Δp, ... follow.

package methods

import (
	"context"
	"errors"
	"net"
	"strconv"

	"github.com/Warp-net/libp2p-nat-predict"
)

// LinearSpread is the probability that the next mapping skips one more step of Δp:
// someone else took the port in between. Takeda leaves the number of extra
// candidates open.
const LinearSpread = 0.3

var (
	ErrTooFewProbes = errors.New("linear: at least two answers are needed")
	ErrNoDelta      = errors.New("linear: the port never changed: the NAT is not symmetric")
)

// linear extrapolates the last non-zero difference. It ignores time: the
// counter and poisson methods model that.
type linear struct {
	rng   natpredict.PortRange
	last  int
	delta int
	n     int
}

func NewLinear(rng natpredict.PortRange) natpredict.Method { return &linear{rng: rng} }

func (*linear) Name() string { return "linear" }

func (m *linear) Class() natpredict.Class {
	if abs(m.delta) == 2 {
		return natpredict.ClassParity
	}
	return natpredict.ClassSequential
}

func (m *linear) Reset() { *m = linear{rng: m.rng} }

func (m *linear) Density(o natpredict.Observation) float64 {
	if m.delta == 0 {
		return uniform(m.rng)
	}
	d := m.rng.Signed(m.last, o.ExtPort)
	if d == 0 || d%m.delta != 0 || d/m.delta < 1 {
		return 0
	}
	return geometric(d/m.delta-1, LinearSpread)
}

func (m *linear) Candidates(_ natpredict.Observation, k int) []natpredict.Candidate {
	if m.delta == 0 || k < 1 {
		return nil
	}
	cands := make([]natpredict.Candidate, 0, k)
	for i := range k {
		cands = append(cands, natpredict.Candidate{
			Port:  m.rng.Add(m.last, m.delta*(i+1)),
			Score: geometric(i, LinearSpread),
		})
	}
	return cands
}

// Update keeps Δp when the port does not change: an address-sensitive NAT
// reuses the mapping for another port of the same address.
func (m *linear) Update(o natpredict.Observation) {
	if m.n > 0 {
		if d := m.rng.Signed(m.last, o.ExtPort); d != 0 {
			m.delta = d
		}
	}
	m.last = o.ExtPort
	m.n++
}

// Sensitivity is how the NAT allocates, from Takeda's four requests.
type Sensitivity string

const (
	Cone             Sensitivity = "cone"
	AddressSensitive Sensitivity = "address-sensitive"
	PortSensitive    Sensitivity = "port-sensitive"
)

// LinearMeasurement is the outcome of MeasureLinear.
type LinearMeasurement struct {
	Sensitivity Sensitivity
	Delta       int
	Consistent  bool // the same Δp showed up at least twice
	Candidates  []int
	Last        natpredict.Observation
}

// MeasureLinear sends Takeda's four requests from one socket, in order: (Da,Dp),
// (Da,Cp), (Ca,Dp), (Ca,Cp), and returns Δp and the next k ports.
func MeasureLinear(ctx context.Context, s natpredict.Sampler, da, ca string, dp, cp int, k int) (LinearMeasurement, error) {
	var obs []natpredict.Observation
	for _, dst := range []string{hostPort(da, dp), hostPort(da, cp), hostPort(ca, dp), hostPort(ca, cp)} {
		o, err := s.Probe(ctx, dst)
		if err != nil {
			return LinearMeasurement{}, err
		}
		obs = append(obs, o)
	}
	return classifyLinear(obs, k)
}

func classifyLinear(obs []natpredict.Observation, k int) (LinearMeasurement, error) {
	if len(obs) < 2 {
		return LinearMeasurement{}, ErrTooFewProbes
	}
	rng := natpredict.DefaultRange
	var deltas []int
	changed := make([]bool, len(obs)-1)
	for i := 1; i < len(obs); i++ {
		if d := rng.Signed(obs[i-1].ExtPort, obs[i].ExtPort); d != 0 {
			deltas = append(deltas, d)
			changed[i-1] = true
		}
	}
	m := LinearMeasurement{Last: obs[len(obs)-1], Sensitivity: PortSensitive}
	switch {
	case len(deltas) == 0:
		m.Sensitivity = Cone
		return m, ErrNoDelta
	case len(obs) == 4 && !changed[0] && changed[1] && !changed[2]:
		m.Sensitivity = AddressSensitive
	}
	m.Delta = deltas[len(deltas)-1]
	for _, d := range deltas[:len(deltas)-1] {
		m.Consistent = m.Consistent || d == m.Delta
	}
	for i := range k {
		m.Candidates = append(m.Candidates, rng.Add(m.Last.ExtPort, m.Delta*(i+1)))
	}
	return m, nil
}

func hostPort(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
