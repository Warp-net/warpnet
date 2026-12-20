// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The NAT port mapping model of Yao, Hwang and Yeh
// ("Mathematical Model of NAT Port Mapping", AASRI Procedia 8, 2014): most
// NATs are linear with slope 1, the rest follow an N-order jump function, N
// parallel lines with one slope, x[n] = M·n + B[n mod N]. The differences of
// consecutive ports then repeat with period N, and a first-order jump
// function is the linear model. Fitting order N takes 2N ports.
//
// The paper's full text was not available; the formula is reconstructed from
// its abstract and figures: N parallel auxiliary lines, a mod over their
// intercepts B[n], 2N points to fit, and the second-order example with
// differences {+12, −4}.
//
// The paper has no other hosts behind the NAT. Here they move n on as a
// poisson process, as in poisson.go: the next port is x[n+1+j], j foreign
// allocations later, so the differences only repeat on a quiet NAT. A jump
// function is a lattice: period P = M·N, and the N intercepts are N residues
// mod P that name the line a port lies on. The ports a noisy NAT gives out
// still lie on the lattice, and their positions on it count the foreign
// allocations in between.

package methods

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
)

const (
	// JumpMaxOrder is the highest N tried.
	JumpMaxOrder = 4
	// JumpMaxPeriod is the longest period P tried on noisy ports.
	JumpMaxPeriod = 64
	// JumpBreak is the pause that ends a probe series: the foreign
	// allocations across it are too many to count, so the gap tells only
	// that both ports lie on the lattice.
	JumpBreak = 30 * time.Second
	// JumpPrior is the prior of the jump functions of order 2 and up: most
	// NATs are linear.
	JumpPrior   = 0.01
	jumpHistory = 8 * JumpMaxOrder
	// JumpRun is the probability that the next port of a jump function
	// whose ports have only run in a line so far stays on the line. Linear
	// NATs are what linear.go, counter.go and poisson.go model; here a line
	// is a jump function that has not jumped yet.
	JumpRun = 0.5
	// jumpSlopePrior is the share of linear NATs with slope 1, and again of
	// those with slope 2.
	jumpSlopePrior = 0.45
	// The prior of the foreign allocation rate is a Gamma(shape, rate) as in
	// poisson.go, but vaguer: other hosts may open from none to hundreds of
	// mappings a second, and the first gap of a busy NAT must not rule the
	// lattice out.
	jumpPriorShape = 0.5
	jumpPriorRate  = 0.02 // seconds
)

// lattice is a jump function: line i holds the ports lines[i] + P·q, and the
// port of line i and cycle q is the n-th mapping, n = N·q + i.
type lattice struct {
	period int
	lines  []int
}

// fit is one lattice the ports lie on, its posterior weight and the posterior
// of the foreign allocation rate along it.
type fit struct {
	*lattice
	weight float64
	sumK   float64 // foreign allocations over the history
	sumT   float64 // seconds over the history
}

// jump weighs every lattice the ports lie on by its prior and the marginal
// likelihood of the ports, and follows them, with the foreign allocations of
// poisson.go in between. Few ports fit many lattices; averaging over them keeps an early
// wrong one from ruling out the true next port.
type jump struct {
	rng   natpredict.PortRange
	ports []int
	times []time.Time
	fits  []fit
}

func NewJump(rng natpredict.PortRange) natpredict.Method { return &jump{rng: rng} }

func (*jump) Name() string { return "jump" }

// Class is the class of the heaviest lattice: parity if all its ports have
// one parity.
func (m *jump) Class() natpredict.Class {
	if len(m.fits) > 0 && m.fits[0].parity() {
		return natpredict.ClassParity
	}
	return natpredict.ClassSequential
}

func (m *jump) Reset() { *m = jump{rng: m.rng} }

func (m *jump) Update(o natpredict.Observation) {
	m.ports = append(m.ports, o.ExtPort)
	m.times = append(m.times, o.Time)
	if len(m.ports) > jumpHistory {
		m.ports = m.ports[len(m.ports)-jumpHistory:]
		m.times = m.times[len(m.times)-jumpHistory:]
	}
	m.fits = m.weigh()
}

// weigh is every lattice the ports lie on, heaviest first, with weights that
// sum to one.
func (m *jump) weigh() []fit {
	var (
		fits []fit
		seen = map[string]struct{}{}
		top  = math.Inf(-1)
	)
	add := func(l *lattice) {
		if l == nil {
			return
		}
		key := m.key(l)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		s, ok := l.score(m.rng, m.ports, m.times)
		if !ok {
			return
		}
		f := fit{lattice: l, weight: s}
		for i := 1; i < len(m.ports); i++ {
			dt := m.times[i].Sub(m.times[i-1])
			if dt > JumpBreak {
				continue
			}
			j, _ := l.foreign(m.rng, m.ports[i-1], m.ports[i])
			f.sumK += float64(j)
			f.sumT += seconds(dt)
		}
		fits = append(fits, f)
		top = max(top, s)
	}
	add(m.cycle())
	for p := 1; p <= JumpMaxPeriod; p++ {
		add(m.residues(p))
	}
	var sum float64
	for i := range fits {
		fits[i].weight = math.Exp(fits[i].weight - top)
		sum += fits[i].weight
	}
	kept := fits[:0]
	for _, f := range fits {
		if f.weight /= sum; f.weight >= jumpMinWeight {
			kept = append(kept, f)
		}
	}
	slices.SortStableFunc(kept, func(a, b fit) int {
		switch {
		case a.weight > b.weight:
			return -1
		case a.weight < b.weight:
			return 1
		}
		return 0
	})
	return kept
}

// jumpMinWeight is the weight below which a lattice is dropped.
const jumpMinWeight = 1e-4

// key names the ports a lattice hands out after the first port, so a lattice
// found twice counts once.
func (m *jump) key(l *lattice) string {
	n, ok := l.index(m.ports[0])
	if !ok {
		return ""
	}
	key := make([]byte, 0, 8*(len(l.lines)+2))
	key = strconv.AppendInt(key, int64(l.period), 10)
	for i := range len(l.lines) + 1 {
		key = append(key, ',')
		key = strconv.AppendInt(key, int64(l.port(m.rng, n+i)), 10)
	}
	return string(key)
}

// density is the probability of a port dt after the last one under f; after
// a break, every port of the lattice is as likely as the next.
func (m *jump) density(f fit, port int, dt float64) float64 {
	if dt > JumpBreak.Seconds() {
		if _, ok := f.index(port); !ok {
			return 0
		}
		return float64(f.period) / float64(len(f.lines)) * uniform(m.rng)
	}
	j, ok := f.foreign(m.rng, m.ports[len(m.ports)-1], port)
	if !ok {
		return 0
	}
	return negBin(j, jumpPriorShape+f.sumK, jumpPriorRate+f.sumT, dt)
}

// Density before any fit is uniform over the orders not yet tested: every
// order the ports already ruled out takes its share away, so a NAT without
// any order stops looking like a jump function that is still warming up.
func (m *jump) Density(o natpredict.Observation) float64 {
	if len(m.fits) == 0 {
		open := 0
		for n := 1; n <= JumpMaxOrder; n++ {
			if 2*n > len(m.ports) {
				open++
			}
		}
		return uniform(m.rng) * float64(open) / JumpMaxOrder
	}
	dt := seconds(o.Time.Sub(m.times[len(m.times)-1]))
	var p float64
	for _, f := range m.fits {
		d := m.density(f, o.ExtPort, dt)
		if len(f.lines) == 1 {
			// a run of a jump function that has not jumped yet: the
			// jump may come now
			d = JumpRun*d + (1-JumpRun)*uniform(m.rng)
		}
		p += f.weight * d
	}
	return p
}

// Candidates are the best ports of every lattice, scored over all of them.
func (m *jump) Candidates(q natpredict.Observation, k int) []natpredict.Candidate {
	if len(m.fits) == 0 || k < 1 {
		return nil
	}
	dt := seconds(q.Time.Sub(m.times[len(m.times)-1]))
	last := m.ports[len(m.ports)-1]
	seen := map[int]struct{}{}
	var cands []natpredict.Candidate
	for _, f := range m.fits {
		a, b := jumpPriorShape+f.sumK, jumpPriorRate+f.sumT
		mean := a / b * dt
		limit := min(maxForeign, int(mean+10*math.Sqrt(mean*(1+dt/b))+float64(k)))
		n, _ := f.index(last)
		ports := make([]natpredict.Candidate, 0, limit+1)
		for j := 0; j <= limit; j++ {
			ports = append(ports, natpredict.Candidate{Port: f.port(m.rng, n+1+j), Score: negBin(j, a, b, dt)})
		}
		for _, c := range topK(ports, k) {
			if _, ok := seen[c.Port]; ok {
				continue
			}
			seen[c.Port] = struct{}{}
			o := q
			o.ExtPort = c.Port
			cands = append(cands, natpredict.Candidate{Port: c.Port, Score: m.Density(o)})
		}
	}
	return topK(cands, k)
}

// cycle is the lattice of the smallest N whose last differences repeat with
// period N, with at least 2N ports behind it.
func (m *jump) cycle() *lattice {
	d := len(m.ports) - 1
	diff := func(i int) int { return m.rng.Signed(m.ports[i], m.ports[i+1]) }
	for n := 1; n <= JumpMaxOrder && 2*n <= len(m.ports); n++ {
		ok := d > n
		for k := d - 1; ok && k >= n; k-- {
			ok = diff(k) == diff(k-n) && diff(k) != 0
		}
		if !ok {
			continue
		}
		l := &lattice{lines: make([]int, n)}
		p := m.ports[d-n]
		for i := range n {
			l.lines[i] = p
			l.period += diff(d - n + i)
			p = m.rng.Add(p, diff(d-n+i))
		}
		if l.valid() {
			return l
		}
	}
	return nil
}

// residues is the lattice of period p whose lines are the residues of the
// ports in increasing order, nil if more than JumpMaxOrder lines are needed
// or the lattice is every port.
func (m *jump) residues(p int) *lattice {
	seen := make(map[int]struct{}, JumpMaxOrder+1)
	for _, port := range m.ports {
		seen[mod(port, p)] = struct{}{}
		if len(seen) > JumpMaxOrder {
			return nil
		}
	}
	if len(seen) == p && p > 1 || 2*len(seen)-1 > len(m.ports) {
		return nil
	}
	l := &lattice{period: p, lines: make([]int, 0, len(seen))}
	for r := range seen {
		l.lines = append(l.lines, r)
	}
	slices.Sort(l.lines)
	return l
}

// parity reports whether every port of the lattice has the parity of the
// first.
func (l *lattice) parity() bool {
	if l.period%2 != 0 {
		return false
	}
	for _, c := range l.lines {
		if mod(c-l.lines[0], 2) != 0 {
			return false
		}
	}
	return true
}

// valid reports whether every line has a residue of its own, so a port names
// its line.
func (l *lattice) valid() bool {
	if l.period <= 0 {
		return false
	}
	seen := make(map[int]struct{}, len(l.lines))
	for _, c := range l.lines {
		r := mod(c, l.period)
		if _, ok := seen[r]; ok {
			return false
		}
		seen[r] = struct{}{}
	}
	return true
}

// index is n of a port, false if the port is off the lattice.
func (l *lattice) index(port int) (int, bool) {
	for i, c := range l.lines {
		if mod(port-c, l.period) == 0 {
			q := (port - c) / l.period
			return len(l.lines)*q + i, true
		}
	}
	return 0, false
}

// port is the n-th port, wrapped into the range.
func (l *lattice) port(rng natpredict.PortRange, n int) int {
	q, i := divMod(n, len(l.lines))
	return rng.Add(rng.Lo, l.lines[i]+l.period*q-rng.Lo)
}

// foreign is the number of lattice ports between two ports, false if either
// is off the lattice or the gap is too long for traffic.
func (l *lattice) foreign(rng natpredict.PortRange, from, to int) (int, bool) {
	a, ok := l.index(from)
	if !ok {
		return 0, false
	}
	b, ok := l.index(to)
	if !ok {
		return 0, false
	}
	if b <= a {
		// the counter wrapped around the range
		b += len(l.lines) * (rng.Size() + l.period - 1) / l.period
	}
	j := b - a - 1
	if j < 0 || j > maxForeign {
		return 0, false
	}
	return j, true
}

// score is the log marginal likelihood of the ports under the lattice plus
// its log prior. Every gap is scored by the negative binomial the rate
// posterior of the gaps before it gives, the way Density scores the next
// port, so a lattice cannot buy its weight with a rate fitted after the fact.
// A gap across a break counts only by its ports lying on the lattice: every
// lattice port is as likely there.
func (l *lattice) score(rng natpredict.PortRange, ports []int, times []time.Time) (float64, bool) {
	var (
		ll         float64
		sumK, sumT float64
	)
	for i := 1; i < len(ports); i++ {
		dt := times[i].Sub(times[i-1])
		if dt > JumpBreak {
			if _, ok := l.index(ports[i]); !ok {
				return 0, false
			}
			ll += math.Log(float64(l.period) / float64(len(l.lines)) * uniform(rng))
			continue
		}
		j, ok := l.foreign(rng, ports[i-1], ports[i])
		if !ok {
			return 0, false
		}
		d := negBin(j, jumpPriorShape+sumK, jumpPriorRate+sumT, seconds(dt))
		if d == 0 {
			return 0, false
		}
		ll += math.Log(d)
		sumK += float64(j)
		sumT += seconds(dt)
	}
	return ll + l.prior(), true
}

// prior is the log prior of the lattice. A linear NAT, N = 1, takes
// 1 − JumpPrior: the counter of slope 1 and the parity keeping counter of
// slope 2 (RFC 4787 §4.2.2) jumpSlopePrior each, slope P ≥ 3 a share
// 2/(P·(P−1)) of the rest. A jump function, N ≥ 2 and so P ≥ 3, takes
// JumpPrior, period P 3/(P·(P+1)) of it, N is uniform over the orders the
// period allows, and the lines besides the first port's are uniform over the
// C(P−1, N−1) ways to choose them.
func (l *lattice) prior() float64 {
	p, lines := float64(l.period), len(l.lines)
	if lines == 1 {
		if l.period <= 2 {
			return math.Log((1 - JumpPrior) * jumpSlopePrior)
		}
		return math.Log((1 - JumpPrior) * (1 - 2*jumpSlopePrior) * 2 / (p * (p - 1)))
	}
	orders := float64(min(JumpMaxOrder, l.period-1) - 1)
	return math.Log(3*JumpPrior/(p*(p+1))) - math.Log(orders) - logChoose(l.period-1, lines-1)
}

func logChoose(n, k int) float64 {
	a, _ := math.Lgamma(float64(n) + 1)
	b, _ := math.Lgamma(float64(k) + 1)
	c, _ := math.Lgamma(float64(n-k) + 1)
	return a - b - c
}

func mod(a, b int) int {
	return (a%b + b) % b
}

func divMod(a, b int) (int, int) {
	r := mod(a, b)
	return (a - r) / b, r
}
