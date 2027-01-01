// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package node

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoremem"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	"github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/require"
)

type lateBlock struct {
	mx      sync.Mutex
	id      string
	allowed int
}

func (b *lateBlock) IsBlocklisted(peerId []byte) bool {
	b.mx.Lock()
	defer b.mx.Unlock()
	if warpnet.WarpPeerID(peerId).String() != b.id {
		return false
	}
	if b.allowed > 0 {
		b.allowed--
		return false
	}
	return true
}

func TestABlockThatLandsMidConnectionStillCutsThePeer(t *testing.T) {
	for name, checksPassed := range map[string]int{
		"after the handshake, before the upgrade": 2,
		"after the upgrade, before registration":  3,
	} {
		t.Run(name, func(t *testing.T) {
			opts := append([]libp2p.Option{}, warpnet.CommonOptions...)
			remote, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))...)
			require.NoError(t, err)
			t.Cleanup(func() { _ = remote.Close() })
			block := &lateBlock{id: remote.ID().String(), allowed: checksPassed}
			member, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), NewBlocklistOption(block))...)
			require.NoError(t, err)
			t.Cleanup(func() { _ = member.Close() })

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = remote.Connect(ctx, peer.AddrInfo{ID: member.ID(), Addrs: member.Addrs()})
			require.Eventually(t, func() bool {
				return len(member.Network().ConnsToPeer(remote.ID())) == 0 &&
					len(remote.Network().ConnsToPeer(member.ID())) == 0
			}, 5*time.Second, 20*time.Millisecond, "the peer blocked mid-connection is left with no connection")
		})
	}
}

type mutableBlocklist struct {
	mx  sync.Mutex
	ids map[string]bool
}

func (b *mutableBlocklist) IsBlocklisted(peerId []byte) bool {
	b.mx.Lock()
	defer b.mx.Unlock()
	return b.ids[warpnet.WarpPeerID(peerId).String()]
}

func (b *mutableBlocklist) add(peerId string) {
	b.mx.Lock()
	defer b.mx.Unlock()
	b.ids[peerId] = true
}

func TestTheGaterCutsAPeerBlockedWhileConnected(t *testing.T) {
	opts := append([]libp2p.Option{}, warpnet.CommonOptions...)
	block := &mutableBlocklist{ids: map[string]bool{}}
	member, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), newBlocklistOption(block, 20*time.Millisecond))...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = member.Close() })
	blocked, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = blocked.Close() })
	other, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	memberInfo := peer.AddrInfo{ID: member.ID(), Addrs: member.Addrs()}
	require.NoError(t, blocked.Connect(ctx, memberInfo))
	require.NoError(t, other.Connect(ctx, memberInfo))

	block.add(blocked.ID().String())
	require.Eventually(t, func() bool {
		return len(member.Network().ConnsToPeer(blocked.ID())) == 0
	}, 5*time.Second, 20*time.Millisecond, "the gater closes what the blocked peer already had open")
	require.Eventually(t, func() bool {
		return len(member.Peerstore().Addrs(blocked.ID())) == 0
	}, 5*time.Second, 20*time.Millisecond, "and the peerstore forgets it")
	require.NotEmpty(t, member.Network().ConnsToPeer(other.ID()), "and leaves every other peer connected")
}

type certifiedPeerstore interface {
	peerstore.Peerstore
	peerstore.CertifiedAddrBook
}

// lateRestore is a peerstore on a slow machine: a clear lands late, and
// identify's disconnect-time restore of the addresses it read lands later.
type lateRestore struct {
	certifiedPeerstore

	delay time.Duration
}

func (s *lateRestore) AddAddrs(p peer.ID, addrs []multiaddr.Multiaddr, ttl time.Duration) {
	if ttl == peerstore.RecentlyConnectedAddrTTL && len(addrs) > 0 {
		time.Sleep(2 * s.delay)
	}
	s.certifiedPeerstore.AddAddrs(p, addrs, ttl)
}

func (s *lateRestore) ClearAddrs(p peer.ID) {
	time.Sleep(s.delay)
	s.certifiedPeerstore.ClearAddrs(p)
}

func TestABlockedPeerStaysForgottenWhenIdentifyRestoresItsAddrs(t *testing.T) {
	const delay = 200 * time.Millisecond
	ps, err := pstoremem.NewPeerstore()
	require.NoError(t, err)
	opts := append([]libp2p.Option{}, warpnet.CommonOptions...)
	block := &mutableBlocklist{ids: map[string]bool{}}
	member, err := libp2p.New(append(opts,
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Peerstore(&lateRestore{certifiedPeerstore: ps, delay: delay}),
		newBlocklistOption(block, 20*time.Millisecond),
	)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = member.Close() })
	blocked, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = blocked.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, blocked.Connect(ctx, peer.AddrInfo{ID: member.ID(), Addrs: member.Addrs()}))
	require.Eventually(t, func() bool {
		return len(member.Peerstore().Addrs(blocked.ID())) > 0
	}, 5*time.Second, 20*time.Millisecond, "identify records the peer's addresses")

	block.add(blocked.ID().String())
	require.Eventually(t, func() bool {
		return len(member.Network().ConnsToPeer(blocked.ID())) == 0
	}, 5*time.Second, 20*time.Millisecond, "the gater closes the blocked peer's connection")
	time.Sleep(5 * delay)
	require.Empty(t, member.Peerstore().Addrs(blocked.ID()), "addresses identify restores on disconnect are wiped too")
}

func TestFindRelayNodeIdReadsTheRelayFromACircuitAddress(t *testing.T) {
	relayHost, err := libp2p.New(libp2p.NoListenAddrs)
	require.NoError(t, err)
	t.Cleanup(func() { _ = relayHost.Close() })

	circuit, err := warpnet.NewMultiaddr("/ip4/1.2.3.4/tcp/4001/p2p/" + relayHost.ID().String() + "/p2p-circuit")
	require.NoError(t, err)
	relayNodeId, ok := findRelayNodeId(circuit)
	require.True(t, ok)
	require.Equal(t, relayHost.ID(), relayNodeId)

	direct, err := warpnet.NewMultiaddr("/ip4/1.2.3.4/tcp/4001/p2p/" + relayHost.ID().String())
	require.NoError(t, err)
	_, ok = findRelayNodeId(direct)
	require.False(t, ok)
}

func TestNewAutoRelayOptionDropsSelf(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")
	other := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: self}, {ID: other}}, self),
	)
	require.NoError(t, err)
	require.NoError(t, h.Close())
}

func TestNewAutoRelayOptionEmptyListIsInert(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")

	h, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: self}}, self),
	)
	require.NoError(t, err)
	require.NoError(t, h.Close())
}

func newRelayHost(t *testing.T, opts ...libp2p.Option) warpnet.P2PNode {
	t.Helper()
	h, err := libp2p.New(append(opts,
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	require.Eventually(t, func() bool {
		return warpnet.IsRelay(h.Mux().Protocols())
	}, 10*time.Second, 50*time.Millisecond)
	return h
}

// A peer next to the node must not take the slot of a bootstrap relay: nobody
// outside the LAN can dial a circuit through it.
func TestNewAutoRelayOptionReservesOnStaticRelayOnly(t *testing.T) {
	static, lan := newRelayHost(t), newRelayHost(t)

	ps, err := pstoremem.NewPeerstore()
	require.NoError(t, err)
	ps.AddAddrs(lan.ID(), lan.Addrs(), time.Hour)
	require.NoError(t, ps.AddProtocols(lan.ID(), lan.Mux().Protocols()...))

	natted, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Peerstore(ps),
		libp2p.ForceReachabilityPrivate(),
		NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: static.ID(), Addrs: static.Addrs()}}, ""),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = natted.Close() })

	require.Eventually(t, func() bool {
		return natted.ConnManager().IsProtected(static.ID(), "autorelay")
	}, 30*time.Second, 50*time.Millisecond)
	require.False(t, natted.ConnManager().IsProtected(lan.ID(), "autorelay"))
}

func TestRelaySourceFallsBackToPublicRelays(t *testing.T) {
	const (
		static       = "12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j"
		public       = "12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU"
		lan          = "12D3KooWNXSGyfTuYc3JznW48jay73BtQgHszWfPpyF581EWcpGJ"
		natted       = "12D3KooWLsmeXSpzJStZNYG2mVHYESuvkwRzi2wvHkrYVdDG5sgP"
		member       = "12D3KooWHD133zkNmqtjDwfpJUmGMWFXnyJ1aJHYZtPgoYw2q3kB"
		publicAddr   = "/ip4/1.2.3.4/tcp/4001"
		lanAddr      = "/ip4/192.168.1.131/tcp/4001"
		circuitAddr  = "/ip4/5.6.7.8/tcp/4001/p2p/" + static + "/p2p-circuit"
		fallbackAddr = "/ip4/1.2.3.4/tcp/4001/p2p/" + public + "/p2p-circuit"
	)
	var (
		mx         sync.Mutex
		advertised []warpnet.WarpAddress
	)
	advertise := func(addrs ...string) {
		mx.Lock()
		defer mx.Unlock()
		advertised = make([]warpnet.WarpAddress, 0, len(addrs))
		for _, a := range addrs {
			advertised = append(advertised, multiaddr.StringCast(a))
		}
	}
	manager, err := connmgr.NewConnManager(1, 2)
	require.NoError(t, err)
	host, err := libp2p.New(
		libp2p.NoListenAddrs,
		libp2p.ConnectionManager(manager),
		libp2p.AddrsFactory(func([]warpnet.WarpAddress) []warpnet.WarpAddress {
			mx.Lock()
			defer mx.Unlock()
			return slices.Clone(advertised)
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.Close() })

	known := func(id string, protocol warpnet.WarpProtocolID, addrs ...string) {
		pid := warpnet.FromStringToPeerID(id)
		for _, a := range addrs {
			host.Peerstore().AddAddr(pid, multiaddr.StringCast(a), time.Hour)
		}
		require.NoError(t, host.Peerstore().AddProtocols(pid, protocol))
	}
	known(public, proto.ProtoIDv2Hop, publicAddr)
	known(lan, proto.ProtoIDv2Hop, lanAddr, circuitAddr)
	known(natted, proto.ProtoIDv2Hop, publicAddr)
	known(member, proto.ProtoIDv2Stop, publicAddr)
	priorities := newNodeReachabilityManager(manager)
	priorities.SetPriority(warpnet.FromStringToPeerID(public), warpnet.ReachabilityPublic)
	priorities.SetPriority(warpnet.FromStringToPeerID(natted), warpnet.ReachabilityPrivate)

	source := &relaySource{static: []warpnet.WarpAddrInfo{{ID: warpnet.FromStringToPeerID(static)}}}
	source.setNode(host)
	query := func() (ids []string) {
		for info := range source.peers(t.Context(), 0) {
			ids = append(ids, info.ID.String())
		}
		return ids
	}

	require.Equal(t, []string{static}, query(), "the first query leaves the slots to the static relays")
	require.Equal(t, []string{static, public}, query(), "no slot there: other public relays may serve")
	advertise(fallbackAddr)
	require.Equal(t, []string{static, public}, query(), "a slot elsewhere is not a static one")
	advertise(circuitAddr)
	require.Equal(t, []string{static}, query(), "a static slot is enough")
	advertise()
	require.Equal(t, []string{static}, query(), "a lost slot goes to the static relays first")
	require.Equal(t, []string{static, public}, query())
}
