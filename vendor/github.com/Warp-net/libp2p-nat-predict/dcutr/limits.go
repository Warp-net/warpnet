// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The limits of the service: how often it probes, how often one peer may
// read its prognosis, and how many predicted ports all CONNECTs carry in a
// minute.

package dcutr

import (
	"errors"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"golang.org/x/time/rate"
)

const (
	defaultProbeGap        = 10 * time.Second
	defaultFetchRate       = 1.0
	defaultFetchBurst      = 3
	defaultCandidateBudget = 512 // ports a minute
	maxFetchLimiters       = 1024

	limitProbe = "probe"
	limitFetch = "fetch"
	limitPorts = "ports"
)

// ErrRateLimited is returned by ProbeNow when a series ran less than
// Config.ProbeGap ago.
var ErrRateLimited = errors.New("natpredict: rate limited")

type limits struct {
	metrics *Metrics

	probeGap  time.Duration
	probeMx   sync.Mutex
	lastProbe time.Time

	fetchRate  rate.Limit
	fetchBurst int
	fetchMx    sync.Mutex
	fetch      map[peer.ID]*rate.Limiter

	ports *rate.Limiter
}

func newLimits(cfg Config, m *Metrics) *limits {
	l := &limits{
		metrics:    m,
		probeGap:   cfg.ProbeGap,
		fetchRate:  rate.Limit(cfg.FetchRate),
		fetchBurst: cfg.FetchBurst,
		fetch:      map[peer.ID]*rate.Limiter{},
	}
	if l.probeGap <= 0 {
		l.probeGap = defaultProbeGap
	}
	if l.fetchRate <= 0 {
		l.fetchRate = defaultFetchRate
	}
	if l.fetchBurst <= 0 {
		l.fetchBurst = defaultFetchBurst
	}
	budget := cfg.CandidateBudget
	if budget <= 0 {
		budget = defaultCandidateBudget
	}
	l.ports = rate.NewLimiter(rate.Limit(float64(budget)/time.Minute.Seconds()), budget)
	return l
}

// allowSeries lets one probe series start per probe gap.
func (l *limits) allowSeries(now time.Time) bool {
	l.probeMx.Lock()
	defer l.probeMx.Unlock()
	if !l.lastProbe.IsZero() && now.Sub(l.lastProbe) < l.probeGap {
		l.metrics.inc(MetricRateLimited, labelWhat, limitProbe)
		return false
	}
	l.lastProbe = now
	return true
}

// allowFetch lets one peer read the prognosis at the fetch rate.
func (l *limits) allowFetch(p peer.ID, now time.Time) bool {
	l.fetchMx.Lock()
	defer l.fetchMx.Unlock()
	lim, ok := l.fetch[p]
	if !ok {
		if len(l.fetch) >= maxFetchLimiters {
			l.pruneFetch(now)
		}
		lim = rate.NewLimiter(l.fetchRate, l.fetchBurst)
		l.fetch[p] = lim
	}
	if lim.AllowN(now, 1) {
		return true
	}
	l.metrics.inc(MetricRateLimited, labelWhat, limitFetch)
	return false
}

// pruneFetch forgets the peers whose bucket has refilled: they are idle.
func (l *limits) pruneFetch(now time.Time) {
	for p, lim := range l.fetch {
		if lim.TokensAt(now) >= float64(l.fetchBurst) {
			delete(l.fetch, p)
		}
	}
	if len(l.fetch) >= maxFetchLimiters {
		clear(l.fetch)
	}
}

// allowPorts spends n predicted ports of the budget.
func (l *limits) allowPorts(n int, now time.Time) bool {
	if l.ports.AllowN(now, n) {
		return true
	}
	l.metrics.inc(MetricRateLimited, labelWhat, limitPorts)
	return false
}
