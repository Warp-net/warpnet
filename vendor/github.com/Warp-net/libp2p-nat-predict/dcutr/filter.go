// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package dcutr

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/methods"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

const (
	ReasonNoData        = "no_data"
	ReasonStale         = "stale"
	ReasonLowCoverage   = "low_coverage"
	ReasonUnpredictable = "unpredictable"
	ReasonPunchFailed   = "punch_failed"
	ReasonRateLimited   = "rate_limited"

	attemptWindow = time.Minute
	labelReason   = "reason"
	labelSource   = "source"
)

// prognoser is the part of the predictor the filter reads.
type prognoser interface {
	Prognosis(t time.Time, localPort int, k int) natpredict.Prognosis
}

type filterConfig struct {
	Planner     methods.Waves
	MinCoverage float64       // a wave must hold the next port with this probability
	MaxAge      time.Duration // of the last observation
	LegacyWave  int           // cap for peers that do not speak the natpredict protocol
	Port        func() int    // local TCP port the punch dials from
	Supports    func(peer.ID) bool
	Metrics     *Metrics
	Allow       func(ports int, now time.Time) bool // the port budget; nil lets all through
	Now         func() time.Time
}

type attempt struct {
	n  int
	at time.Time
}

type sent struct {
	ports []int
	at    time.Time
}

// filter is a holepunch.AddrFilter: it adds the predicted ports of our NAT to
// the addresses DCUtR sends in CONNECT. The remote dials every address at
// once, so a prognosis hit opens the mapping our own dial creates.
// Old peers only see more addresses: the DCUtR contract is unchanged.
type filter struct {
	cfg       filterConfig
	prognoser prognoser

	mx       sync.Mutex
	attempts map[peer.ID]attempt
	sent     map[peer.ID]sent
}

func newFilter(p prognoser, cfg filterConfig) *filter {
	if cfg.MinCoverage <= 0 {
		cfg.MinCoverage = 0.2
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 10 * time.Minute
	}
	if cfg.LegacyWave <= 0 {
		cfg.LegacyWave = 4
	}
	if cfg.Port == nil {
		cfg.Port = func() int { return 0 }
	}
	if cfg.Supports == nil {
		cfg.Supports = func(peer.ID) bool { return false }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &filter{cfg: cfg, prognoser: p, attempts: map[peer.ID]attempt{}, sent: map[peer.ID]sent{}}
}

func (f *filter) FilterLocal(remote peer.ID, addrs []ma.Multiaddr) []ma.Multiaddr {
	now := f.cfg.Now()
	prog := f.prognoser.Prognosis(now, f.cfg.Port(), f.cfg.Planner.Max())
	cands, reason := f.choose(remote, prog, now)
	if reason != "" {
		f.cfg.Metrics.inc(MetricRelayFallback, labelReason, reason)
	}
	if len(cands) == 0 {
		return addrs
	}
	if f.cfg.Allow != nil && !f.cfg.Allow(len(cands), now) {
		f.cfg.Metrics.inc(MetricRelayFallback, labelReason, ReasonRateLimited)
		return addrs
	}

	out := slices.Clone(addrs)
	ports := make([]int, 0, len(cands))
	for _, c := range cands {
		a, err := ma.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", prog.ExtIP, c.Port))
		if err != nil || slices.ContainsFunc(out, a.Equal) {
			continue
		}
		out = append(out, a)
		ports = append(ports, c.Port)
	}
	f.mx.Lock()
	f.sent[remote] = sent{ports: ports, at: now}
	f.mx.Unlock()
	f.cfg.Metrics.add(MetricCandidates, len(ports))
	return out
}

// FilterRemote keeps the remote addresses: its own filter already ranked them.
func (f *filter) FilterRemote(_ peer.ID, addrs []ma.Multiaddr) []ma.Multiaddr {
	return addrs
}

// choose returns the ports to advertise, or why none are worth it. A NAT that
// is not symmetric needs no prognosis: the observed address works as is.
func (f *filter) choose(remote peer.ID, prog natpredict.Prognosis, now time.Time) ([]natpredict.Candidate, string) {
	switch {
	case prog.Observations == 0 || !prog.ExtIP.Is4():
		return nil, ReasonNoData
	case !prog.Class.Symmetric():
		return nil, ""
	case now.Sub(prog.ObservedAt) > f.cfg.MaxAge:
		return nil, ReasonStale
	}
	supports := f.cfg.Supports(remote)
	if !prog.Class.Predictable() {
		if f.cfg.Planner.SprayBudget > 0 && supports {
			return prog.Candidates[:min(f.cfg.Planner.SprayBudget, len(prog.Candidates))], ""
		}
		return nil, ReasonUnpredictable
	}
	wave := f.cfg.Planner.Plan(prog.Candidates, remote.String(), now).Wave(f.nextAttempt(remote, now))
	if !supports {
		wave.Candidates = wave.Candidates[:min(f.cfg.LegacyWave, len(wave.Candidates))]
	}
	if wave.Coverage() < f.cfg.MinCoverage {
		return nil, ReasonLowCoverage
	}
	return wave.Candidates, ""
}

// nextAttempt counts the CONNECTs to one peer: DCUtR retries a few times in a
// row, each retry is the next wave.
func (f *filter) nextAttempt(remote peer.ID, now time.Time) int {
	f.mx.Lock()
	defer f.mx.Unlock()
	a := f.attempts[remote]
	if now.Sub(a.at) > attemptWindow {
		a.n = 0
	}
	n := a.n
	f.attempts[remote] = attempt{n: n + 1, at: now}
	for id, other := range f.attempts {
		if now.Sub(other.at) > attemptWindow {
			delete(f.attempts, id)
		}
	}
	return n
}

// confirm scores the prognosis once a direct connection to remote shows the
// port our NAT really allocated.
func (f *filter) confirm(remote peer.ID, port int) {
	f.mx.Lock()
	s, ok := f.sent[remote]
	delete(f.sent, remote)
	f.mx.Unlock()
	if !ok || f.cfg.Now().Sub(s.at) > attemptWindow {
		return
	}
	f.cfg.Metrics.hit(slices.Index(s.ports, port)+1, labelSource, "punch")
}

// failed counts a punch that advertised a prognosis and still failed.
func (f *filter) failed(remote peer.ID) {
	f.mx.Lock()
	s, ok := f.sent[remote]
	delete(f.sent, remote)
	f.mx.Unlock()
	if ok && f.cfg.Now().Sub(s.at) <= attemptWindow {
		f.cfg.Metrics.inc(MetricRelayFallback, labelReason, ReasonPunchFailed)
	}
}
