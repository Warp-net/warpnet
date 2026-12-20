// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Low-TTL hole punching (Wei, Yamada, Yoshida, Goto 2008;
// Tobe, Shimoda, Goto 2010): packets with a small TTL cross our own NAT and
// open a mapping there, then die before they reach the peer's NAT, so they
// open holes without tripping the peer's filter. Keller et al. (2022) send
// such packets with TTL 8.
//
// ChooseTTL finds the TTL from the ICMP Time Exceeded messages of the
// routers on the way. Probe reads the external port out of such a message,
// which works only on a NAT that breaks RFC 5508 REQ-4a and leaves the
// translated port in the quoted header; a compliant NAT reverts it to the
// local port, and Probe reports ErrReverted.
//
// Reading ICMP needs a raw socket: net.ListenPacket("ip4:icmp", "0.0.0.0"),
// root or CAP_NET_RAW.

package methods

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"golang.org/x/net/ipv4"
)

const (
	// LowTTLDefault is a common choice for a home NAT: it crosses the NAT and
	// the first provider router.
	LowTTLDefault = 2
	// KellerDropTTL is the TTL Keller et al. use for packets meant to die.
	lowTTLTimeout = time.Second
	maxICMP       = 1500
)

var (
	ErrReverted  = errors.New("lowttl: the NAT reverted the quoted header to the local port (RFC 5508 REQ-4a)")
	ErrNoICMP    = errors.New("lowttl: no time exceeded message for the probe")
	ErrPathShort = errors.New("lowttl: the peer is too close to stop a packet between the NATs")
)

// LowTTLOpen sends one packet with the given TTL from conn to every port of ip and
// restores the socket's TTL afterwards.
func LowTTLOpen(conn *net.UDPConn, ip netip.Addr, ports []int, ttl int, payload []byte) (int, error) {
	pc := ipv4.NewConn(conn)
	prev, err := pc.TTL()
	if err != nil {
		return 0, err
	}
	if err := pc.SetTTL(ttl); err != nil {
		return 0, err
	}
	defer func() { _ = pc.SetTTL(prev) }()
	sent := 0
	for _, p := range ports {
		if _, err := conn.WriteToUDPAddrPort(payload, netip.AddrPortFrom(ip, uint16(p))); err != nil { //nolint:gosec // a port
			return sent, err
		}
		sent++
	}
	return sent, nil
}

// LowTTLProber sends TTL-limited packets from UDP and reads the ICMP errors they
// cause from ICMP.
type LowTTLProber struct {
	UDP     *net.UDPConn
	ICMP    net.PacketConn
	TTL     int // for Probe; LowTTLDefault if 0
	Timeout time.Duration
}

// Hop sends one packet with ttl to dst and returns the router that dropped
// it and what it quoted.
func (p *LowTTLProber) Hop(ctx context.Context, dst netip.AddrPort, ttl int) (netip.Addr, Quote, error) {
	if _, err := LowTTLOpen(p.UDP, dst.Addr(), []int{int(dst.Port())}, ttl, []byte{0}); err != nil {
		return netip.Addr{}, Quote{}, err
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = lowTTLTimeout
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = p.ICMP.SetReadDeadline(deadline)
	buf := make([]byte, maxICMP)
	for {
		n, from, err := p.ICMP.ReadFrom(buf)
		if err != nil {
			return netip.Addr{}, Quote{}, errors.Join(ErrNoICMP, err)
		}
		q, err := ParseTimeExceeded(buf[:n])
		if err != nil || q.Protocol != protoUDP || q.Dst != dst {
			continue
		}
		router, _ := netip.ParseAddr(hostOf(from))
		return router.Unmap(), q, nil
	}
}

// ChooseTTL walks the path to dst and returns the TTL of the first hop with
// a public address: the packet has crossed every NAT on our side there. It
// must die before the peer, so a path of that length or less is too short.
func (p *LowTTLProber) ChooseTTL(ctx context.Context, dst netip.AddrPort, maxTTL int) (int, error) {
	for ttl := 1; ttl <= maxTTL; ttl++ {
		router, _, err := p.Hop(ctx, dst, ttl)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			continue
		}
		if router == dst.Addr() {
			return 0, ErrPathShort
		}
		if router.IsGlobalUnicast() && !router.IsPrivate() && !isShared(router) {
			return ttl, nil
		}
	}
	return 0, ErrPathShort
}

// Probe is a Sampler without a server for a NAT that leaks the translated
// port in ICMP errors.
func (p *LowTTLProber) Probe(ctx context.Context, dst string) (natpredict.Observation, error) {
	ap, err := netip.ParseAddrPort(dst)
	if err != nil {
		return natpredict.Observation{}, err
	}
	ttl := p.TTL
	if ttl <= 0 {
		ttl = LowTTLDefault
	}
	sent := time.Now()
	_, q, err := p.Hop(ctx, ap, ttl)
	if err != nil {
		return natpredict.Observation{}, err
	}
	local := p.UDP.LocalAddr().(*net.UDPAddr).Port //nolint:forcetypeassert // a UDPConn
	if int(q.Src.Port()) == local {
		return natpredict.Observation{}, ErrReverted
	}
	return natpredict.Observation{
		Time: sent, LocalPort: local, Dest: dst, ExtIP: q.Src.Addr(), ExtPort: int(q.Src.Port()),
	}, nil
}

// isShared is 100.64.0.0/10, the carrier-grade NAT range (RFC 6598).
func isShared(a netip.Addr) bool {
	return netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

func hostOf(a net.Addr) string {
	if a == nil {
		return ""
	}
	if h, _, err := net.SplitHostPort(a.String()); err == nil {
		return h
	}
	return a.String()
}
