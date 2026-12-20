// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The doubled exchange delay expected value method (DEVM) and
// the random-symmetric heuristic of Keller, Hoßfeld and von Mammen,
// "Edge-Case Integration into Established NAT Traversal Techniques", ICCE
// 2022.
//
// A progressing symmetric NAT gets one target that deliberately overshoots:
// the expected port after the exchange delay t_p plus the expected port after
// another t_p. Its peer opens KellerProgressingOpen ports, so the punch works
// whenever the target lies at or above a port it really opened. A random
// symmetric NAT gets a monitored port plus 1 or 2; the paper found no gain
// over random ports against cone peers, a small one against progressing peers.

package methods

import (
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

// The schedule the paper measured with.
const (
	KellerRateSamples     = 100                   // requests to the server for the traffic rate
	KellerRateSpacing     = 8 * time.Millisecond  // between them
	KellerInterval        = 10 * time.Millisecond // Δt, the prediction step
	KellerProgressingOpen = 150                   // ports the progressing peer opens
	KellerRandomRounds    = 17                    // rounds of the random-symmetric peer
	KellerRandomPerRound  = 180                   // packets per round, about 3000 in all
	KellerRoundGap        = 500 * time.Millisecond
	KellerConePackets     = 30 // packets of the cone peer, from one port
	KellerDropTTL         = 8  // TTL of packets meant to die on the way
	KellerTypeCheckGap    = 10 * time.Millisecond
)

// TrafficRate is Algorithm 1: foreign allocations per second from ports
// sampled over span. A difference of maxDelta or more, or one that goes
// back, counts as 1: a jump, not traffic. The paper does not give maxDelta.
// As printed, it subtracts the number of samples; the number of differences
// is subtracted here, the allocations that were our own.
func TrafficRate(ports []int, span time.Duration, maxDelta int) float64 {
	if len(ports) < 2 || span <= 0 {
		return 0
	}
	sum := 0
	for i := 1; i < len(ports); i++ {
		d := ports[i] - ports[i-1]
		if d < 1 || d >= maxDelta {
			d = 1
		}
		sum += d
	}
	return float64(sum-(len(ports)-1)) / span.Seconds()
}

// kellerSteps is i = round(t_p / Δt).
func kellerSteps(tp, dt time.Duration) int {
	if dt <= 0 {
		return 0
	}
	return int(math.Round(tp.Seconds() / dt.Seconds()))
}

// DEVM is the target for a progressing symmetric NAT:
//
//	predPORT = natPORT + round(t_p·λ) + i + i·λ·Δt,  i = round(t_p/Δt)
func DEVM(natPort int, lambda float64, tp, dt time.Duration, rng natpredict.PortRange) int {
	i := float64(kellerSteps(tp, dt))
	off := math.Round(tp.Seconds()*lambda) + math.Round(i+i*lambda*dt.Seconds())
	return rng.Add(natPort, int(off))
}

// DPSM is DEVM with the second term drawn as in PSM.
func DPSM(natPort int, lambda float64, tp, dt time.Duration, r *rand.Rand, rng natpredict.PortRange) int {
	off := int(math.Round(tp.Seconds() * lambda))
	for range kellerSteps(tp, dt) {
		off += 1 + PoissonSample(lambda, dt, r)
	}
	return rng.Add(natPort, off)
}

// RandomTarget is the heuristic for a random symmetric NAT (§IV.C): a random
// monitored port plus 1 or 2.
func RandomTarget(monitored []int, r *rand.Rand, rng natpredict.PortRange) int {
	if len(monitored) == 0 {
		return rng.Lo + r.IntN(rng.Size())
	}
	return rng.Add(monitored[r.IntN(len(monitored))], 1+r.IntN(2))
}

// SmallestTarget is the variant of §VI: the smallest monitored port plus 1
// or 2.
func SmallestTarget(monitored []int, r *rand.Rand, rng natpredict.PortRange) int {
	if len(monitored) == 0 {
		return rng.Lo + r.IntN(rng.Size())
	}
	return rng.Add(slices.Min(monitored), 1+r.IntN(2))
}
