// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The distributions the methods score ports with.

package methods

import (
	"math"
	"slices"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

// poissonPMF is P(k) of a poissonPMF count with mean mu.
func poissonPMF(k int, mu float64) float64 {
	if mu <= 0 {
		if k == 0 {
			return 1
		}
		return 0
	}
	lk, _ := math.Lgamma(float64(k) + 1)
	return math.Exp(float64(k)*math.Log(mu) - mu - lk)
}

// negBin is P(k) of a poissonPMF count over dt seconds whose rate has a
// Gamma(shape a, rate b) posterior: the rate uncertainty widens the poissonPMF.
func negBin(k int, a, b, dt float64) float64 {
	if dt <= 0 {
		if k == 0 {
			return 1
		}
		return 0
	}
	lk, _ := math.Lgamma(float64(k) + a)
	l1, _ := math.Lgamma(float64(k) + 1)
	la, _ := math.Lgamma(a)
	return math.Exp(lk - l1 - la + a*math.Log(b/(b+dt)) + float64(k)*math.Log(dt/(b+dt)))
}

// geometric is P(k) = (1-q)·q^k.
func geometric(k int, q float64) float64 {
	if k < 0 {
		return 0
	}
	return (1 - q) * math.Pow(q, float64(k))
}

// uniform is the probability of one port of the range.
func uniform(rng natpredict.PortRange) float64 {
	return 1 / float64(rng.Size())
}

// topK sorts by score, best first, and keeps k. Ties keep their order.
func topK(cands []natpredict.Candidate, k int) []natpredict.Candidate {
	slices.SortStableFunc(cands, func(a, b natpredict.Candidate) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	return cands[:min(max(k, 0), len(cands))]
}

// seconds is d in seconds, never negative.
func seconds(d time.Duration) float64 {
	return max(d.Seconds(), 0)
}
