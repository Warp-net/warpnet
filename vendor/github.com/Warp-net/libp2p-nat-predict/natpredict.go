// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package natpredict predicts the external port a symmetric NAT allocates
// next. Every prediction method from the literature lives in its own package
// and implements Method; package mixture weighs them against each other.
package natpredict

import (
	"context"
	"net/netip"
	"time"
)

// Observation is one external mapping created from a local socket.
type Observation struct {
	Time      time.Time
	LocalPort int
	Dest      string // host:port the mapping was created towards
	ExtIP     netip.Addr
	ExtPort   int
}

// Candidate is a predicted external port and its probability.
type Candidate struct {
	Port  int     `json:"port"`
	Score float64 `json:"score"`
}

// Class is the kind of port allocator a method assumes.
type Class string

const (
	ClassUnknown        Class = "unknown"
	ClassPreserving     Class = "preserving"  // external port equals the local one
	ClassIndependent    Class = "independent" // one mapping for every destination
	ClassSequential     Class = "sequential"  // a shared counter, step 1
	ClassParity         Class = "parity"      // a shared counter, step 2
	ClassPerDestination Class = "per_destination"
	ClassBlock          Class = "block" // a port block per subscriber, CGN style
	ClassRandom         Class = "random"
)

// Predictable reports whether a mapping towards a new destination can be
// predicted better than by chance.
func (c Class) Predictable() bool {
	return c == ClassSequential || c == ClassParity || c == ClassBlock
}

// Symmetric reports whether every destination gets its own mapping, so the
// address other peers observe is useless for a hole punch.
func (c Class) Symmetric() bool {
	switch c {
	case ClassSequential, ClassParity, ClassPerDestination, ClassBlock, ClassRandom:
		return true
	default:
		return false
	}
}

// Method is one port prediction method. It learns from the mappings a NAT
// made and scores the port of the next one. Density and Candidates read the
// state before an observation; Update then folds the observation in.
type Method interface {
	Name() string
	Class() Class
	// Density is the probability of o.ExtPort for a mapping made at o.Time
	// from o.LocalPort towards o.Dest.
	Density(o Observation) float64
	// Candidates are the k most likely ports of such a mapping, best first.
	Candidates(q Observation, k int) []Candidate
	Update(o Observation)
	Reset()
}

// Sampler sends one probe from its socket and returns the mapping it created.
type Sampler interface {
	Probe(ctx context.Context, dst string) (Observation, error)
}

// Socket is a sampler bound to a local port.
type Socket interface {
	Sampler
	LocalPort() int
	Close() error
}

// Opener opens a socket on a chosen local port, 0 for any. Methods that steer
// the local port need it: port preservation and change source port.
type Opener func(ctx context.Context, localPort int) (Socket, error)

// PortRange is the range a NAT allocates external ports from.
type PortRange struct {
	Lo, Hi int
}

var DefaultRange = PortRange{Lo: 1024, Hi: 65535}

func (r PortRange) Size() int {
	return r.Hi - r.Lo + 1
}

func (r PortRange) Contains(p int) bool {
	return p >= r.Lo && p <= r.Hi
}

// Add moves p by d ports, wrapping around the range.
func (r PortRange) Add(p, d int) int {
	n := r.Size()
	return r.Lo + ((p-r.Lo+d)%n+n)%n
}

// Delta is the forward distance from one port to another, in [0, Size).
func (r PortRange) Delta(from, to int) int {
	n := r.Size()
	return ((to-from)%n + n) % n
}

// Signed is the shortest distance from one port to another, in (-Size/2, Size/2].
func (r PortRange) Signed(from, to int) int {
	d := r.Delta(from, to)
	if d > r.Size()/2 {
		d -= r.Size()
	}
	return d
}

// Prognosis is a ranked list of next ports with the class it was made under.
type Prognosis struct {
	Class        Class
	Confidence   float64 // posterior weight of Class
	Candidates   []Candidate
	Coverage     float64 // probability that the next port is one of Candidates
	ExtIP        netip.Addr
	ObservedAt   time.Time
	Observations int
}
