// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The probe series: one local socket, many destinations, each reporting the
// external address it saw.

package dcutr

import (
	"context"
	"errors"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

type observer interface {
	Observe(ctx context.Context, o natpredict.Observation) error
}

var errNoTargets = errors.New("natpredict: the prober has no targets")

const retryPeriod = time.Minute

// series probes targets one by one, interval apart, and feeds every answer to
// obs until want answers came back (0: all targets). Probes go out in order: a
// concurrent burst would hide the allocation order from the model.
func series(ctx context.Context, s natpredict.Sampler, targets []string, interval time.Duration, want int, obs observer) (sent, answered int, err error) {
	for i, dst := range targets {
		if want > 0 && answered >= want {
			break
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return sent, answered, ctx.Err()
			case <-time.After(interval):
			}
		}
		sent++
		o, err := s.Probe(ctx, dst)
		if err != nil {
			continue
		}
		answered++
		_ = obs.Observe(ctx, o)
	}
	return sent, answered, nil
}

// probeLoop runs a series every Period. Many DHT nodes a lookup returns are gone,
// so it asks for Spare times more targets than the Count answers it wants.
type probeLoop struct {
	Prober   Prober
	Observer observer
	Count    int
	Spare    int
	Interval time.Duration
	Period   time.Duration
	OnSeries func(sent, answered int, err error)
	// Allow gates every series; nil lets all through.
	Allow func() bool
}

func (l probeLoop) run(ctx context.Context) {
	if l.Period <= 0 {
		return
	}
	for {
		sent, answered, err := l.once(ctx)
		if l.OnSeries != nil {
			l.OnSeries(sent, answered, err)
		}
		next := l.Period
		if err != nil {
			next = min(next, retryPeriod) // the DHT may still be bootstrapping
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (l probeLoop) once(ctx context.Context) (int, int, error) {
	if l.Allow != nil && !l.Allow() {
		return 0, 0, ErrRateLimited
	}
	targets, err := l.Prober.ProbeTargets(ctx, l.Count*max(l.Spare, 1))
	if err != nil {
		return 0, 0, err
	}
	if len(targets) == 0 {
		return 0, 0, errNoTargets
	}
	return series(ctx, l.Prober, targets, l.Interval, l.Count, l.Observer)
}
