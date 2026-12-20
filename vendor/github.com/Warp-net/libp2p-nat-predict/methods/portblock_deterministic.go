// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package methods

import (
	"encoding/binary"
	"errors"
	"net/netip"

	"github.com/Warp-net/libp2p-nat-predict"
)

// A deterministic CGN computes the external address and port block of a
// subscriber from its inside address, so the block is known before the
// first mapping. Within the block ports are still picked at random or in
// order, so the prognosis narrows to the block, not to one port.

var ErrOutside = errors.New("portblock: the address is outside the configured range")

const maxPort = 65535

// RFC7422 is the sequential algorithm (A = 0) of RFC 7422 §2: every outside
// address serves C inside addresses, each gets (65536 − R)/(C + D) ports, the
// blocks follow each other after the R reserved ports, and the D blocks left
// over form the dynamic pool.
type RFC7422 struct {
	Reserved int // R
	Ratio    int // C, inside addresses per outside address
	Dynamic  int // D
}

// PortsPerUser is (65536 − R)/(C + D).
func (c RFC7422) PortsPerUser() int {
	if c.Ratio+c.Dynamic <= 0 {
		return 0
	}
	return (maxPort + 1 - c.Reserved) / (c.Ratio + c.Dynamic)
}

// Block is the outside address index and the port block of the user-th inside
// address, counted from 0.
func (c RFC7422) Block(user int) (outside int, ports natpredict.PortRange) {
	n := c.PortsPerUser()
	if n == 0 || user < 0 {
		return 0, natpredict.PortRange{}
	}
	k := user % c.Ratio
	lo := c.Reserved + k*n
	return user / c.Ratio, natpredict.PortRange{Lo: lo, Hi: lo + n - 1}
}

// DynamicPool is what is left after the C blocks.
func (c RFC7422) DynamicPool() natpredict.PortRange {
	return natpredict.PortRange{Lo: c.Reserved + c.Ratio*c.PortsPerUser(), Hi: maxPort}
}

// Juniper is Junos deterministic NAT: the block of a private address follows
// from its offset in the private prefix, Pr_Offset × Block_Size, spread over
// the public addresses at ceil(N_priv/N_pub) blocks each, from port 1024.
type Juniper struct {
	BasePrivate netip.Addr
	Private     int // N_priv
	BasePublic  netip.Addr
	Public      int // N_pub
	BlockSize   int // 0: int(64512 / ceil(N_priv/N_pub))
}

func (j Juniper) perPublic() int {
	return (j.Private + j.Public - 1) / max(j.Public, 1)
}

func (j Juniper) blockSize() int {
	if j.BlockSize > 0 {
		return j.BlockSize
	}
	return 64512 / max(j.perPublic(), 1)
}

// Map is the public address and port block of a private address.
func (j Juniper) Map(private netip.Addr) (netip.Addr, natpredict.PortRange, error) {
	off := int(v4(private)) - int(v4(j.BasePrivate))
	if !private.Is4() || off < 0 || off >= j.Private || j.Public <= 0 {
		return netip.Addr{}, natpredict.PortRange{}, ErrOutside
	}
	size := j.blockSize()
	portOff := off * size
	rounded := j.perPublic() * size
	pub := addV4(j.BasePublic, uint32(portOff/rounded)) //nolint:gosec // non-negative and below N_pub
	lo := 1024 + portOff%rounded
	return pub, natpredict.PortRange{Lo: lo, Hi: min(lo+size-1, maxPort)}, nil
}

// Cisco is predefined (sequential) NAT: inside address k gets the block
// Start + k·PortLimit of an outside address and moves to the next outside
// address once one is full. Distribution over CPU cores may change it.
type Cisco struct {
	Start     int // dynamic-port-range start, 1024 by default
	PortLimit int // 2048 by default, 256 to 16384
}

func (c Cisco) defaults() Cisco {
	if c.Start == 0 {
		c.Start = 1024
	}
	if c.PortLimit == 0 {
		c.PortLimit = 2048
	}
	return c
}

// Block is the outside address index and the port block of the inside-th
// inside address, counted from 0.
func (c Cisco) Block(inside int) (outside int, ports natpredict.PortRange) {
	c = c.defaults()
	perAddr := (maxPort + 1 - c.Start) / c.PortLimit
	if perAddr <= 0 || inside < 0 {
		return 0, natpredict.PortRange{}
	}
	lo := c.Start + inside%perAddr*c.PortLimit
	return inside / perAddr, natpredict.PortRange{Lo: lo, Hi: lo + c.PortLimit - 1}
}

func v4(a netip.Addr) uint32 {
	b := a.As4()
	return binary.BigEndian.Uint32(b[:])
}

func addV4(a netip.Addr, n uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v4(a)+n)
	return netip.AddrFrom4(b)
}
