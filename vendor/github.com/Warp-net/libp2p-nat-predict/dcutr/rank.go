// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package dcutr

import (
	"slices"

	"github.com/Warp-net/libp2p-nat-predict"
)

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
