// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The change source port method (CSPM; Wang et al.,
// ICCGI 2006, as compared by Huang et al., ICCIA 2019): instead of guessing
// the external port, walk the local port until the NAT maps it to the
// external port you need. It works where the external port follows the local
// one: a NAT that preserves ports or shifts them by a fixed offset. Huang et
// al. measured it falling from about 95% success without foreign traffic to
// about 5% at 350 new connections a second, and note that applications
// rarely may change their source port.

package methods

import (
	"context"
	"errors"

	"github.com/Warp-net/libp2p-nat-predict"
)

var ErrSourcePortNotFound = errors.New("sourceport: no local port mapped to the target within the budget")

// SourcePortResult is the local port that got the target external port.
type SourcePortResult struct {
	LocalPort   int
	Observation natpredict.Observation
	Tries       int
}

// ChangeSourcePort opens sockets on chosen local ports and probes dst from each until
// one is mapped to target. It tries target itself first (a preserving NAT),
// then the local port the last observed offset points at, then walks around
// it. Every socket is a new flow, so every try is a fresh mapping. Budget
// caps the sockets opened.
func ChangeSourcePort(ctx context.Context, open natpredict.Opener, dst string, target, budget int) (SourcePortResult, error) {
	rng := natpredict.DefaultRange
	tried := map[int]struct{}{}
	guess, step := target, 0
	for tries := 1; tries <= budget; tries++ {
		local := guess
		for range 2 * rng.Size() {
			if _, ok := tried[local]; !ok && rng.Contains(local) {
				break
			}
			step++
			local = guess + spiral(step)
		}
		tried[local] = struct{}{}

		o, err := probeFrom(ctx, open, local, dst)
		if err != nil {
			if ctx.Err() != nil {
				return SourcePortResult{}, ctx.Err()
			}
			continue
		}
		if o.ExtPort == target {
			return SourcePortResult{LocalPort: local, Observation: o, Tries: tries}, nil
		}
		next := target - (o.ExtPort - local)
		if _, ok := tried[next]; !ok && rng.Contains(next) {
			guess, step = next, 0
		}
	}
	return SourcePortResult{}, ErrSourcePortNotFound
}

func probeFrom(ctx context.Context, open natpredict.Opener, local int, dst string) (natpredict.Observation, error) {
	s, err := open(ctx, local)
	if err != nil {
		return natpredict.Observation{}, err
	}
	defer func() { _ = s.Close() }()
	return s.Probe(ctx, dst)
}

// spiral is 1, -1, 2, -2, ...
func spiral(step int) int {
	if step%2 == 1 {
		return (step + 1) / 2
	}
	return -step / 2
}
