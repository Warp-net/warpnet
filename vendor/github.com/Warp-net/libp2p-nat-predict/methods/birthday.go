// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The birthday spray for a fully random allocator: the
// side behind the random NAT opens K sockets towards the peer, the peer
// probes M random ports, and they meet with probability
// P = 1 − (1 − K/N)^M ≈ 1 − e^(−K·M/N); with K = M that is 1 − e^(−K²/N).
//
// Tailscale ("How NAT traversal works"): 256 sockets on the hard side,
// about 100 probes a second on the easy side; 1024 probes give 98%. Two
// random NATs need about 170,000 probes a side for 99.9%. EasyTier: 84
// sockets on the symmetric side, 600–799 random ports a round on the cone
// side. DCUtR in libp2p does not spray.

package methods

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

const (
	TailscaleSockets = 256
	TailscaleRate    = 100 // probes per second
	EasyTierSockets  = 84
	EasyTierRoundMin = 600
	EasyTierRoundMax = 799
)

// SprayDuration is how long probes take at rate per second.
func SprayDuration(probes int, rate float64) time.Duration {
	if rate <= 0 {
		return 0
	}
	return time.Duration(float64(probes) / rate * float64(time.Second))
}

// BirthdayProbability that k1 ports opened on one side and k2 ports probed from the
// other share at least one port out of n.
func BirthdayProbability(k1, k2, n int) float64 {
	if n <= 0 || k1 <= 0 || k2 <= 0 {
		return 0
	}
	return 1 - math.Pow(1-float64(min(k1, n))/float64(n), float64(k2))
}

// PortsFor is the K each side needs for a meeting probability p.
func PortsFor(p float64, n int) int {
	if p <= 0 || n <= 0 {
		return 0
	}
	if p >= 1 {
		return n
	}
	return int(math.Ceil(math.Sqrt(-float64(n) * math.Log(1-p))))
}

// Spray draws k distinct ports of rng that skip excludes.
func Spray(k int, rng natpredict.PortRange, skip func(port int) bool, r *rand.Rand) []int {
	k = min(k, rng.Size())
	seen := make(map[int]struct{}, k)
	ports := make([]int, 0, k)
	for tries := 0; len(ports) < k && tries < 16*rng.Size(); tries++ {
		p := rng.Lo + r.IntN(rng.Size())
		if _, ok := seen[p]; ok || (skip != nil && skip(p)) {
			continue
		}
		seen[p] = struct{}{}
		ports = append(ports, p)
	}
	return ports
}

// birthday is the uniform allocator: no structure, the baseline every other
// method has to beat.
type birthday struct {
	rng natpredict.PortRange
}

func NewBirthday(rng natpredict.PortRange) natpredict.Method { return &birthday{rng: rng} }

func (*birthday) Name() string                  { return string(natpredict.ClassRandom) }
func (*birthday) Class() natpredict.Class       { return natpredict.ClassRandom }
func (*birthday) Update(natpredict.Observation) {}
func (*birthday) Reset()                        {}

func (m *birthday) Density(natpredict.Observation) float64 {
	return uniform(m.rng)
}

// Candidates is a spray seeded by the query, so a prognosis is reproducible.
func (m *birthday) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	r := rand.New(rand.NewPCG(uint64(q.Time.UnixNano()), uint64(q.LocalPort))) //nolint:gosec // a reproducible spray, not a secret
	ports := Spray(k, m.rng, nil, r)
	cands := make([]natpredict.Candidate, len(ports))
	for i, p := range ports {
		cands[i] = natpredict.Candidate{Port: p, Score: uniform(m.rng)}
	}
	return cands
}
