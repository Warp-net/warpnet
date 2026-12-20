// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The counters of the service, in the Prometheus text format. Readers get
// them through Service.Metrics; only the service writes them.

package dcutr

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
)

const (
	MetricClass         = "natpredict_class_total"
	MetricTop1Hit       = "natpredict_top1_hit_total"
	MetricTop8Hit       = "natpredict_top8_hit_total"
	MetricTop64Hit      = "natpredict_top64_hit_total"
	MetricEvaluated     = "natpredict_evaluated_total"
	MetricObservations  = "natpredict_observations_total"
	MetricRelayFallback = "natpredict_relay_fallback_total"
	MetricProbePackets  = "natpredict_probe_packets_total"
	MetricCandidates    = "natpredict_punch_candidates_total"
	MetricResets        = "natpredict_resets_total"
	MetricRateLimited   = "natpredict_rate_limited_total"
)

// Metrics is a set of labelled counters. The zero value is ready to use.
type Metrics struct {
	mx       sync.Mutex
	counters map[string]uint64
}

// add adds v to the counter name{labels}; labels go as key, value pairs.
func (r *Metrics) add(name string, v int, labels ...string) {
	if r == nil || v <= 0 {
		return
	}
	key := seriesKey(name, labels)
	r.mx.Lock()
	defer r.mx.Unlock()
	if r.counters == nil {
		r.counters = map[string]uint64{}
	}
	r.counters[key] += uint64(v) //nolint:gosec // v > 0
}

func (r *Metrics) inc(name string, labels ...string) {
	r.add(name, 1, labels...)
}

// Get is the counter name{labels}.
func (r *Metrics) Get(name string, labels ...string) uint64 {
	if r == nil {
		return 0
	}
	r.mx.Lock()
	defer r.mx.Unlock()
	return r.counters[seriesKey(name, labels)]
}

// hit counts the rank of a port that was then really allocated.
func (r *Metrics) hit(rank int, labels ...string) {
	r.inc(MetricEvaluated, labels...)
	for _, c := range []struct {
		name string
		top  int
	}{{MetricTop1Hit, 1}, {MetricTop8Hit, 8}, {MetricTop64Hit, 64}} {
		if rank >= 1 && rank <= c.top {
			r.inc(c.name, labels...)
		}
	}
}

// WriteText writes every counter in the Prometheus text format.
func (r *Metrics) WriteText(w io.Writer) error {
	for _, line := range r.lines() {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// String is every counter on one line, for a log.
func (r *Metrics) String() string {
	return strings.Join(r.lines(), ", ")
}

func (r *Metrics) lines() []string {
	if r == nil {
		return nil
	}
	r.mx.Lock()
	defer r.mx.Unlock()
	lines := make([]string, 0, len(r.counters))
	for key, v := range r.counters {
		lines = append(lines, fmt.Sprintf("%s %d", key, v))
	}
	slices.Sort(lines)
	return lines
}

func seriesKey(name string, labels []string) string {
	if len(labels) < 2 {
		return name
	}
	pairs := make([]string, 0, len(labels)/2)
	for i := 0; i+1 < len(labels); i += 2 {
		pairs = append(pairs, fmt.Sprintf("%s=%q", labels[i], labels[i+1]))
	}
	return name + "{" + strings.Join(pairs, ",") + "}"
}
