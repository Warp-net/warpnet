// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package dcutr

import (
	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/methods"
)

// defaultMethods is every predicting method with a prior over classes: most NATs map
// independently, and random is the most common symmetric allocator.
func defaultMethods(rng natpredict.PortRange) ([]natpredict.Method, map[natpredict.Class]float64) {
	ms := []natpredict.Method{
		methods.NewPreservation(rng),
		methods.NewIndependent(rng),
		methods.NewLinear(rng),
		methods.NewJump(rng),
		methods.NewCounter(rng),
		methods.NewPoisson(rng, 1),
		methods.NewPoisson(rng, 2),
		methods.NewPerDestination(rng),
	}
	for _, s := range methods.PortBlockSizes {
		ms = append(ms, methods.NewPortBlock(rng, s))
	}
	ms = append(ms, methods.NewBirthday(rng))
	prior := map[natpredict.Class]float64{
		natpredict.ClassPreserving:     0.15,
		natpredict.ClassIndependent:    0.25,
		natpredict.ClassSequential:     0.15,
		natpredict.ClassParity:         0.05,
		natpredict.ClassPerDestination: 0.05,
		natpredict.ClassBlock:          0.10,
		natpredict.ClassRandom:         0.25,
	}
	return ms, prior
}
