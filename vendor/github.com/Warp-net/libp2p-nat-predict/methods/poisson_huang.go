// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package methods

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

// The functions below are the methods of Huang, Wang, Fu, Zhang, He and Liu,
// "Study of A Novel Predictable poisson poisson for Traversing Symmetric NAT"
// (ICCIA 2019). λ is per second here; the paper counts per millisecond.

// PoissonRate is the maximum likelihood λ of the network traffic model (NTM, eq. 1)
// from consecutive mappings of one socket: the allocations other hosts made
// between ours (a gap of step·(1+j) holds j of them) over the elapsed time.
// The paper names the estimator but gives no formula; for a poisson process
// it is total events over total time.
func PoissonRate(obs []natpredict.Observation, rng natpredict.PortRange, step int) float64 {
	step = max(step, 1)
	var k, t float64
	for i := 1; i < len(obs); i++ {
		d := rng.Delta(obs[i-1].ExtPort, obs[i].ExtPort)
		if d == 0 || d%step != 0 || d/step-1 > maxForeign {
			continue
		}
		k += float64(d/step - 1)
		t += seconds(obs[i].Time.Sub(obs[i-1].Time))
	}
	if t <= 0 {
		return 0
	}
	return k / t
}

// EVM is the Expected Value poisson (eq. 3): the ports of predictions
// s = 1..steps, one per interval T after a delay ts,
//
//	prePORT_s = natPORT + s + s·λ·(T + ts)
func EVM(natPort int, lambda float64, T, ts time.Duration, steps int, rng natpredict.PortRange) []int {
	ports := make([]int, 0, steps)
	for s := 1; s <= steps; s++ {
		off := float64(s) + float64(s)*lambda*(T.Seconds()+ts.Seconds())
		ports = append(ports, rng.Add(natPort, int(math.Round(off))))
	}
	return ports
}

// PSM is the poisson Sampling poisson (eq. 4): like EVM, but the foreign
// allocations of every interval are drawn from poisson(λ·T) instead of taken
// at their mean,
//
//	prePORT_s = natPORT + Σ_{i=1..s} (1 + n_i) + s·λ·ts,  n_i ~ poisson(λ·T)
//
// Eq. 4 as printed sums n_0..n_s without the 1 our own packet adds; that is
// kept consistent with eq. 3 here. The sampler of Table 1 draws exponential
// inter-arrival times; as printed it forgets to accumulate them.
func PSM(natPort int, lambda float64, T, ts time.Duration, steps int, r *rand.Rand, rng natpredict.PortRange) []int {
	ports := make([]int, 0, steps)
	sum := 0
	for s := 1; s <= steps; s++ {
		sum += 1 + PoissonSample(lambda, T, r)
		off := float64(sum) + float64(s)*lambda*ts.Seconds()
		ports = append(ports, rng.Add(natPort, int(math.Round(off))))
	}
	return ports
}

// PoissonSample draws the number of arrivals of a poisson process of rate λ in T by
// adding exponential inter-arrival times (Table 1 of the paper).
func PoissonSample(lambda float64, T time.Duration, r *rand.Rand) int {
	if lambda <= 0 || T <= 0 {
		return 0
	}
	n, t := 0, 0.0
	for {
		t += -math.Log(1-r.Float64()) / lambda
		if t > T.Seconds() {
			return n
		}
		n++
	}
}
