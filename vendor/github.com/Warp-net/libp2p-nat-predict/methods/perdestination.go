// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package methods

import (
	"net"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

const maxDestinations = 256

// perDestination keeps a separate counter for every destination host. A host
// it has not seen gives no information, so it classifies such a NAT but
// cannot forecast a mapping towards a new peer.
type perDestination struct {
	rng   natpredict.PortRange
	hosts map[string]*perDestHost
}

type perDestHost struct {
	model natpredict.Method
	seen  time.Time
}

func NewPerDestination(rng natpredict.PortRange) natpredict.Method {
	return &perDestination{rng: rng, hosts: map[string]*perDestHost{}}
}

func (*perDestination) Name() string            { return string(natpredict.ClassPerDestination) }
func (*perDestination) Class() natpredict.Class { return natpredict.ClassPerDestination }
func (m *perDestination) Reset()                { clear(m.hosts) }

func (m *perDestination) Density(o natpredict.Observation) float64 {
	if h, ok := m.hosts[destHost(o.Dest)]; ok {
		return h.model.Density(o)
	}
	return uniform(m.rng)
}

func (m *perDestination) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if h, ok := m.hosts[destHost(q.Dest)]; ok {
		return h.model.Candidates(q, k)
	}
	return nil
}

func (m *perDestination) Update(o natpredict.Observation) {
	name := destHost(o.Dest)
	h, ok := m.hosts[name]
	if !ok {
		if len(m.hosts) >= maxDestinations {
			m.evictOldest()
		}
		h = &perDestHost{model: NewCounter(m.rng)}
		m.hosts[name] = h
	}
	h.model.Update(o)
	h.seen = o.Time
}

func (m *perDestination) evictOldest() {
	var (
		oldest string
		at     time.Time
	)
	for name, h := range m.hosts {
		if oldest == "" || h.seen.Before(at) {
			oldest, at = name, h.seen
		}
	}
	delete(m.hosts, oldest)
}

func destHost(dest string) string {
	if h, _, err := net.SplitHostPort(dest); err == nil {
		return h
	}
	return dest
}
