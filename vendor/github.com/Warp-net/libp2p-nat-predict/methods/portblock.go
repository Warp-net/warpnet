// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Port block allocation of a carrier-grade NAT
// (RFC 7422, Cisco pre-defined NAT, Juniper port block allocation): every
// subscriber owns a block of ports, so the next port lies in the block of the
// last one.

package methods

import (
	"fmt"
	"math"

	"github.com/Warp-net/libp2p-nat-predict"
)

// PortBlockSizes are the block sizes the default set tries: 128 is the Juniper
// default, 249 its deterministic NAT example, 2048 the Cisco default.
var PortBlockSizes = []int{64, 128, 249, 256, 512, 1024, 2048}

// PortBlockConfig lays out the blocks.
type PortBlockConfig struct {
	Size int
	// Start is where the first block begins: the low end of the range by
	// default; Junos microkernel pools start at the first multiple of Size
	// above 1023.
	Start int
	// Sequential hands out the ports of a block in order (the Junos default
	// without random-allocation) instead of at random (RFC 7422 SHOULD).
	Sequential bool
}

// portBlock picks free ports inside the current block and moves on once it
// fills up.
type portBlock struct {
	rng  natpredict.PortRange
	cfg  PortBlockConfig
	size int
	base int
	last int
	used map[int]struct{}
}

// NewPortBlock is a block of size ports with random allocation, laid out from the
// start of the range.
func NewPortBlock(rng natpredict.PortRange, size int) natpredict.Method {
	return NewPortBlockWith(rng, PortBlockConfig{Size: size})
}

func NewPortBlockWith(rng natpredict.PortRange, cfg PortBlockConfig) natpredict.Method {
	if cfg.Start == 0 || cfg.Start < rng.Lo {
		cfg.Start = rng.Lo
	}
	cfg.Size = max(cfg.Size, 1)
	return &portBlock{rng: rng, cfg: cfg, size: cfg.Size, used: map[int]struct{}{}}
}

// AlignedBlockStart is the Junos microkernel start: the first multiple of size above
// 1023.
func AlignedBlockStart(size int) int {
	return (1023/size + 1) * size
}

func (m *portBlock) Name() string {
	if m.cfg.Sequential {
		return fmt.Sprintf("block/%d/seq", m.size)
	}
	return fmt.Sprintf("block/%d", m.size)
}
func (*portBlock) Class() natpredict.Class { return natpredict.ClassBlock }

func (m *portBlock) Reset() {
	m.base, m.last = 0, 0
	clear(m.used)
}

// block is the block a port belongs to; ports below Start form one block.
func (m *portBlock) block(port int) natpredict.PortRange {
	if port < m.cfg.Start {
		return natpredict.PortRange{Lo: m.rng.Lo, Hi: m.cfg.Start - 1}
	}
	lo := m.cfg.Start + (port-m.cfg.Start)/m.size*m.size
	return natpredict.PortRange{Lo: lo, Hi: min(lo+m.size-1, m.rng.Hi)}
}

func (m *portBlock) current() natpredict.PortRange { return m.block(m.base) }

// switchProb grows with the fill of the block: a full block always moves on.
func (m *portBlock) switchProb() float64 {
	return 0.05 + 0.9*float64(len(m.used))/float64(m.current().Size())
}

func (m *portBlock) Density(o natpredict.Observation) float64 {
	if m.last == 0 {
		return uniform(m.rng)
	}
	b, q := m.current(), m.switchProb()
	if !b.Contains(o.ExtPort) {
		return q / float64(m.rng.Size()-b.Size())
	}
	if _, ok := m.used[o.ExtPort]; ok {
		return 0
	}
	if m.cfg.Sequential {
		return (1 - q) * m.inOrder(b, o.ExtPort)
	}
	return (1 - q) / float64(b.Size()-len(m.used))
}

// inOrder is the probability of a port when the block is filled in order:
// the next free one, or a later one if the subscriber's other sockets took
// the ones before.
func (m *portBlock) inOrder(b natpredict.PortRange, port int) float64 {
	free := 0
	for i := 1; i < b.Size(); i++ {
		p := b.Add(m.last, i)
		if _, ok := m.used[p]; ok {
			continue
		}
		if p == port {
			return geometric(free, blockSeqSpread) / (1 - math.Pow(blockSeqSpread, float64(b.Size()-len(m.used))))
		}
		free++
	}
	return 0
}

const blockSeqSpread = 0.3

func (m *portBlock) Update(o natpredict.Observation) {
	if m.last == 0 || !m.current().Contains(o.ExtPort) {
		m.base = m.block(o.ExtPort).Lo
		clear(m.used)
	}
	m.used[o.ExtPort] = struct{}{}
	m.last = o.ExtPort
}

// Candidates are the free ports of the block, starting after the last one:
// a CGN that fills its blocks in order is hit first that way.
func (m *portBlock) Candidates(_ natpredict.Observation, k int) []natpredict.Candidate {
	if m.last == 0 || k < 1 {
		return nil
	}
	b := m.current()
	free := b.Size() - len(m.used)
	if free <= 0 {
		return nil
	}
	stay := 1 - m.switchProb()
	cands := make([]natpredict.Candidate, 0, min(k, free))
	for i := 1; i < b.Size() && len(cands) < k; i++ {
		p := b.Add(m.last, i)
		if _, ok := m.used[p]; ok {
			continue
		}
		score := stay / float64(free)
		if m.cfg.Sequential {
			score = stay * m.inOrder(b, p)
		}
		cands = append(cands, natpredict.Candidate{Port: p, Score: score})
	}
	return cands
}
