// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/meshrelay/p2p"
	"github.com/Warp-net/meshrelay/wire"
)

// nonPublic are the special-purpose ranges netip does not flag itself.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// pickAddrs keeps addresses fit for a TCP punch: at most one IPv4 and one
// IPv6, in the given order.
func pickAddrs(addrs []p2p.Multiaddr, allowPrivate bool) []p2p.Multiaddr {
	var ip4, ip6 p2p.Multiaddr
	for _, a := range addrs {
		if !isPunchable(a, allowPrivate) {
			continue
		}
		if a[0].Code() == p2p.P_IP4 && ip4 == nil {
			ip4 = a
		}
		if a[0].Code() == p2p.P_IP6 && ip6 == nil {
			ip6 = a
		}
	}
	out := make([]p2p.Multiaddr, 0, wire.MaxAddrs)
	if ip4 != nil {
		out = append(out, ip4)
	}
	if ip6 != nil {
		out = append(out, ip6)
	}
	return out
}

// isPunchable accepts only /ip4|ip6/<public ip>/tcp/<non-zero port>: anything
// else received over the air could point a node at someone else's server.
func isPunchable(a p2p.Multiaddr, allowPrivate bool) bool {
	if len(a) != 2 || a[1].Code() != p2p.P_TCP || a[1].Value() == "0" {
		return false
	}
	if c := a[0].Code(); c != p2p.P_IP4 && c != p2p.P_IP6 {
		return false
	}
	ip, ok := netip.AddrFromSlice(a[0].RawValue())
	if !ok {
		return false
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	return allowPrivate || isPublic(ip)
}

func isPublic(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	return !slices.ContainsFunc(nonPublic, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// toWire encodes addresses as multiaddr bytes, the form the radio carries.
func toWire(addrs []p2p.Multiaddr) [][]byte {
	out := make([][]byte, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.Bytes())
	}
	return out
}

// fromWire drops what does not parse; pickAddrs checks the rest.
func fromWire(raw [][]byte) []p2p.Multiaddr {
	out := make([]p2p.Multiaddr, 0, len(raw))
	for _, b := range raw {
		if a, err := p2p.NewMultiaddrBytes(b); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// deltaEstimator picks the lead time Δ between PUNCH_REQ and T: a default
// until the radio delay is measured, then three round trips.
type deltaEstimator struct {
	mx            sync.Mutex
	def, min, max time.Duration
	rtt           time.Duration
}

func newDeltaEstimator(t Timings) *deltaEstimator {
	return &deltaEstimator{def: t.Delta, min: t.MinDelta, max: t.MaxDelta}
}

func (d *deltaEstimator) delta() time.Duration {
	d.mx.Lock()
	defer d.mx.Unlock()
	return d.current()
}

func (d *deltaEstimator) current() time.Duration {
	if d.rtt == 0 {
		return d.def
	}
	return min(max(3*d.rtt, d.min), d.max)
}

// observe follows a spike at once and decays slowly.
func (d *deltaEstimator) observe(rtt time.Duration) {
	d.mx.Lock()
	defer d.mx.Unlock()

	if d.rtt == 0 {
		d.rtt = rtt
		return
	}
	d.rtt = max(rtt, (3*d.rtt+rtt)/4)
}

// timeout makes the next Δ three times longer.
func (d *deltaEstimator) timeout() {
	d.mx.Lock()
	defer d.mx.Unlock()
	d.rtt = min(d.current(), d.max)
}
