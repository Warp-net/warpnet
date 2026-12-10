// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package p2p is the libp2p surface of meshrelay, the way core/warpnet is for
// Warpnet: aliases of the libp2p types and the calls the service makes. The
// other packages reach go-libp2p and multiaddr only through it.
package p2p

import (
	"context"
	"crypto/ed25519"
	"slices"

	"github.com/libp2p/go-libp2p/core/connmgr"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/multiformats/go-multiaddr"
)

const (
	P_IP4     = multiaddr.P_IP4
	P_IP6     = multiaddr.P_IP6
	P_TCP     = multiaddr.P_TCP
	P_CIRCUIT = multiaddr.P_CIRCUIT

	// ProtectTag marks punched connections in the connection manager.
	ProtectTag = "meshrelay"
)

// Error is a string error, so errors can be constants.
type Error string

func (e Error) Error() string {
	return string(e)
}

const ErrNotDirect Error = "p2p: connected, but not directly"

type (
	PeerID      = peer.ID
	AddrInfo    = peer.AddrInfo
	Multiaddr   = multiaddr.Multiaddr
	Network     = network.Network
	Notifiee    = network.Notifiee
	Conn        = network.Conn
	ConnStats   = network.ConnStats
	ConnManager = connmgr.ConnManager
	Peerstore   = peerstore.Peerstore
	PrivKey     = crypto.PrivKey
)

// Host is the part of a go-libp2p host the service uses; host.Host has it.
// Its key signs PUNCH_* and must be ed25519.
type Host interface {
	ID() PeerID
	Addrs() []Multiaddr
	Network() Network
	ConnManager() ConnManager
	Connect(ctx context.Context, pi AddrInfo) error
}

// confirmedAddrsHost is BasicHost with AutoNAT v2. Behind NAT with AutoRelay
// host.Addrs() holds only relay and local addresses, while ConfirmedAddrs
// still lists the public ones the host was observed at.
//
// ConfirmedAddrs is marked experimental in go-libp2p: keep its use here.
type confirmedAddrsHost interface {
	ConfirmedAddrs() (reachable, unreachable, unknown []Multiaddr)
}

func NewMultiaddr(s string) (Multiaddr, error) {
	return multiaddr.NewMultiaddr(s)
}

func NewMultiaddrBytes(b []byte) (Multiaddr, error) {
	return multiaddr.NewMultiaddrBytes(b)
}

// HostKey is the host's key, nil unless it is ed25519.
func HostKey(h Host) ed25519.PrivateKey {
	key := h.Network().Peerstore().PrivKey(h.ID())
	if key == nil || key.Type() != crypto.Ed25519 {
		return nil
	}
	raw, err := key.Raw()
	if err != nil {
		return nil
	}
	return ed25519.PrivateKey(raw)
}

// HostAddrs are the host's own addresses, the confirmed ones when it has them.
func HostAddrs(h Host) []Multiaddr {
	if c, ok := h.(confirmedAddrsHost); ok {
		reachable, unreachable, unknown := c.ConfirmedAddrs()
		if all := slices.Concat(reachable, unreachable, unknown); len(all) > 0 {
			return all
		}
	}
	return h.Addrs()
}

// FromIDToPubKey is the ed25519 key the ID is made of, nil for other IDs.
func FromIDToPubKey(id PeerID) ed25519.PublicKey {
	pub, err := id.ExtractPublicKey()
	if err != nil || pub.Type() != crypto.Ed25519 {
		return nil
	}
	raw, err := pub.Raw()
	if err != nil {
		return nil
	}
	return raw
}

func IDFromPublicKey(pk ed25519.PublicKey) (PeerID, error) {
	pub, err := crypto.UnmarshalEd25519PublicKey(pk)
	if err != nil {
		return "", err
	}
	return peer.IDFromPublicKey(pub)
}

// HolePunchConnect dials the way DCUtR does in holePunchConnect: a
// simultaneous TCP open where the peer with the smaller ID plays the TLS
// client, so the camouflage transport assigns the roles the same way on both
// sides. A direct connection the peer opens first counts as success too.
func HolePunchConnect(ctx context.Context, h Host, remote AddrInfo) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	direct := make(chan struct{}, 1)
	notify := &network.NotifyBundle{ConnectedF: func(_ network.Network, c network.Conn) {
		if c.RemotePeer() == remote.ID && isDirect(c) {
			select {
			case direct <- struct{}{}:
			default:
			}
		}
	}}
	h.Network().Notify(notify)
	defer h.Network().StopNotify(notify)

	isClient := h.ID() < remote.ID
	dctx := network.WithSimultaneousConnect(ctx, isClient, "meshrelay")
	dctx = network.WithForceDirectDial(dctx, "meshrelay")
	dialed := make(chan error, 1)
	go func() { dialed <- h.Connect(dctx, remote) }()

	var err error
	select {
	case err = <-dialed:
	case <-direct:
		cancel()
		<-dialed
	}
	if slices.ContainsFunc(h.Network().ConnsToPeer(remote.ID), isDirect) {
		return nil
	}
	if err == nil {
		err = ErrNotDirect
	}
	return err
}

func isDirect(c Conn) bool {
	return !c.Stat().Limited && !IsRelayMultiaddress(c.RemoteMultiaddr())
}

func IsRelayMultiaddress(a Multiaddr) bool {
	for _, c := range a {
		if c.Code() == P_CIRCUIT {
			return true
		}
	}
	return false
}
