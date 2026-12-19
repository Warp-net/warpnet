// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package methods

import (
	"encoding/binary"
	"errors"
	"net/netip"
)

const (
	icmpTimeExceeded = 11
	icmpHeaderLen    = 8
	ipv4MinHeaderLen = 20
	protoTCP         = 6
	protoUDP         = 17
)

var (
	ErrNotTimeExceeded = errors.New("lowttl: not an ICMP time exceeded message")
	ErrTruncated       = errors.New("lowttl: quoted datagram is truncated")
	ErrNotTransport    = errors.New("lowttl: quoted datagram is neither UDP nor TCP")
)

// Quote is the start of the datagram an ICMP error carries back: the
// addresses as the router that dropped it saw them.
type Quote struct {
	Protocol int
	Src, Dst netip.AddrPort
}

// ParseTimeExceeded reads an ICMPv4 Time Exceeded message, with or without
// the outer IPv4 header, and returns the quoted UDP or TCP endpoints.
func ParseTimeExceeded(b []byte) (Quote, error) {
	if len(b) >= ipv4MinHeaderLen && b[0]>>4 == 4 {
		ihl := int(b[0]&0x0f) * 4
		if ihl < ipv4MinHeaderLen || len(b) < ihl {
			return Quote{}, ErrTruncated
		}
		b = b[ihl:]
	}
	if len(b) < icmpHeaderLen || b[0] != icmpTimeExceeded {
		return Quote{}, ErrNotTimeExceeded
	}
	inner := b[icmpHeaderLen:]
	if len(inner) < ipv4MinHeaderLen || inner[0]>>4 != 4 {
		return Quote{}, ErrTruncated
	}
	ihl := int(inner[0]&0x0f) * 4
	if ihl < ipv4MinHeaderLen || len(inner) < ihl+4 {
		return Quote{}, ErrTruncated
	}
	proto := int(inner[9])
	if proto != protoUDP && proto != protoTCP {
		return Quote{}, ErrNotTransport
	}
	src := netip.AddrFrom4([4]byte(inner[12:16]))
	dst := netip.AddrFrom4([4]byte(inner[16:20]))
	sport := binary.BigEndian.Uint16(inner[ihl : ihl+2])
	dport := binary.BigEndian.Uint16(inner[ihl+2 : ihl+4])
	return Quote{
		Protocol: proto,
		Src:      netip.AddrPortFrom(src, sport),
		Dst:      netip.AddrPortFrom(dst, dport),
	}, nil
}
