// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The engine: the methods weighed against each other, the class decision,
// the reset, and the ranked prognosis of the next external port.

package dcutr

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

var (
	ErrPortOutOfRange = errors.New("natpredict: external port out of range")
)

// evaluation scores an observation against the prognosis made just before it.
type evaluation struct {
	Rank  int // 1-based rank of the observed port, 0 if beyond EvalDepth
	Prob  float64
	Class natpredict.Class
}

type engineOptions struct {
	Range           natpredict.PortRange
	Epsilon         float64
	SwitchThreshold float64 // posterior weight a class needs to take over
	MinObservations int     // before the first class is settled
	CUSUMDrift      float64 // per observation allowance of the surprise sum
	CUSUMLimit      float64 // surprise sum that triggers a reset
	DedupTTL        time.Duration
	EvalDepth       int
	OnEvaluate      func(evaluation)
	OnClass         func(natpredict.Class)
	OnReset         func()
}

func defaultEngineOptions() engineOptions {
	return engineOptions{
		Range:           natpredict.DefaultRange,
		Epsilon:         defaultEpsilon,
		SwitchThreshold: 0.7,
		MinObservations: 3,
		CUSUMDrift:      0.5,
		CUSUMLimit:      6,
		DedupTTL:        2 * time.Minute,
		EvalDepth:       64,
	}
}

type mapping struct {
	port int
	at   time.Time
}

const maxMappings = 1024

// engine is the mixture of methods with a class decision on top. It is safe for
// concurrent use.
type engine struct {
	mx     sync.Mutex
	opts   engineOptions
	mix    *mixture
	class  natpredict.Class
	n      int
	cusum  float64
	last   natpredict.Observation
	recent map[string]mapping
}

// newEngine weighs the default methods.
func newEngine(opts engineOptions) *engine {
	def := defaultEngineOptions()
	if opts.Range == (natpredict.PortRange{}) {
		opts.Range = def.Range
	}
	if opts.Epsilon <= 0 {
		opts.Epsilon = def.Epsilon
	}
	if opts.SwitchThreshold <= 0 {
		opts.SwitchThreshold = def.SwitchThreshold
	}
	if opts.MinObservations <= 0 {
		opts.MinObservations = def.MinObservations
	}
	if opts.CUSUMLimit <= 0 {
		opts.CUSUMDrift, opts.CUSUMLimit = def.CUSUMDrift, def.CUSUMLimit
	}
	if opts.DedupTTL <= 0 {
		opts.DedupTTL = def.DedupTTL
	}
	if opts.EvalDepth <= 0 {
		opts.EvalDepth = def.EvalDepth
	}
	methods, prior := defaultMethods(opts.Range)
	return &engine{
		opts:   opts,
		mix:    newMixture(opts.Range, opts.Epsilon, methods, prior),
		class:  natpredict.ClassUnknown,
		recent: map[string]mapping{},
	}
}

func (p *engine) Observe(_ context.Context, o natpredict.Observation) error {
	if !p.opts.Range.Contains(o.ExtPort) {
		return ErrPortOutOfRange
	}
	if o.Time.IsZero() {
		o.Time = time.Now()
	}
	p.mx.Lock()
	defer p.mx.Unlock()

	if m, ok := p.recent[o.Dest]; ok && o.Dest != "" && m.port == o.ExtPort && o.Time.Sub(m.at) < p.opts.DedupTTL {
		p.recent[o.Dest] = mapping{port: o.ExtPort, at: o.Time}
		return nil
	}
	if p.n > 0 {
		p.surprise(o)
	}
	p.mix.observe(o)
	p.n++
	p.remember(o)
	p.last = o

	leader, w := p.mix.class()
	if leader != p.class && p.n >= p.opts.MinObservations && w >= p.opts.SwitchThreshold {
		p.class = leader
		if p.opts.OnClass != nil {
			p.opts.OnClass(leader)
		}
	}
	return nil
}

// surprise scores o against the current prognosis and runs the CUSUM of its
// log-likelihood ratio to the uniform allocator. A run of misses the model was
// sure about means the NAT restarted or moved: everything is reset.
func (p *engine) surprise(o natpredict.Observation) {
	prob := p.mix.prob(o)
	if p.opts.OnEvaluate != nil {
		rank := 0
		for i, c := range p.mix.candidates(o, p.opts.EvalDepth) {
			if c.Port == o.ExtPort {
				rank = i + 1
				break
			}
		}
		p.opts.OnEvaluate(evaluation{Rank: rank, Prob: prob, Class: p.class})
	}
	g := -math.Log(float64(p.opts.Range.Size())) - math.Log(prob)
	p.cusum = max(0, p.cusum+g-p.opts.CUSUMDrift)
	if p.cusum < p.opts.CUSUMLimit {
		return
	}
	p.mix.reset()
	p.n, p.cusum, p.class = 0, 0, natpredict.ClassUnknown
	clear(p.recent)
	if p.opts.OnReset != nil {
		p.opts.OnReset()
	}
}

func (p *engine) remember(o natpredict.Observation) {
	if o.Dest == "" {
		return
	}
	if len(p.recent) >= maxMappings {
		for dest, m := range p.recent {
			if o.Time.Sub(m.at) >= p.opts.DedupTTL {
				delete(p.recent, dest)
			}
		}
		if len(p.recent) >= maxMappings {
			clear(p.recent)
		}
	}
	p.recent[o.Dest] = mapping{port: o.ExtPort, at: o.Time}
}

func (p *engine) Prognosis(t time.Time, localPort int, k int) natpredict.Prognosis {
	p.mx.Lock()
	defer p.mx.Unlock()
	f := natpredict.Prognosis{
		Class:        p.class,
		Confidence:   p.mix.classWeights()[p.class],
		ExtIP:        p.last.ExtIP,
		ObservedAt:   p.last.Time,
		Observations: p.n,
	}
	if p.n == 0 {
		return f
	}
	f.Candidates = p.mix.candidates(natpredict.Observation{Time: t, LocalPort: localPort}, k)
	for _, c := range f.Candidates {
		f.Coverage += c.Score
	}
	return f
}

func (p *engine) Class() natpredict.Class {
	p.mx.Lock()
	defer p.mx.Unlock()
	return p.class
}

func (p *engine) ClassWeights() map[natpredict.Class]float64 {
	p.mx.Lock()
	defer p.mx.Unlock()
	return p.mix.classWeights()
}

func (p *engine) SetPrior(prior map[natpredict.Class]float64) {
	p.mx.Lock()
	defer p.mx.Unlock()
	p.mix.setPrior(prior)
}
