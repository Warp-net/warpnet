/*

 Warpnet - Decentralized Social Network
 Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
 <github.com.mecdy@passmail.net>

 This program is free software: you can redistribute it and/or modify
 it under the terms of the GNU Affero General Public License as published by
 the Free Software Foundation, either version 3 of the License, or
 (at your option) any later version.

 This program is distributed in the hope that it will be useful,
 but WITHOUT ANY WARRANTY; without even the implied warranty of
 MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 GNU Affero General Public License for more details.

 You should have received a copy of the GNU Affero General Public License
 along with this program.  If not, see <https://www.gnu.org/licenses/>.

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

//nolint:all
package dht

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/ipfs/go-cid"
	ds "github.com/ipfs/go-datastore"
	dssync "github.com/ipfs/go-datastore/sync"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"github.com/stretchr/testify/require"
)

// With reuseport two hosts dialing each other at once meet in a TCP
// simultaneous open and both start TLS as clients, so test hosts dial from
// ephemeral ports.
var ephemeralDialPorts = libp2p.Transport(tcp.NewTCPTransport, tcp.DisableReuseport())

func newHost(t *testing.T) warpnet.P2PNode {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"), ephemeralDialPorts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func memStore() RoutingStorer {
	return dssync.MutexWrap(ds.NewMapDatastore())
}

func TestNewDHTableAppliesOptions(t *testing.T) {
	nodes := []warpnet.WarpAddrInfo{{ID: "peer-1"}}
	d := NewDHTable(context.Background(),
		Network("testnet"),
		RoutingStore(memStore()),
		BootstrapNodes(nodes...),
		AddPeerCallbacks(func(warpnet.WarpPeerID) {}),
		RemovePeerCallbacks(func(warpnet.WarpPeerID) {}),
	)
	require.NotNil(t, d)
	require.Equal(t, "testnet", d.cfg.network)
	require.Equal(t, nodes, d.BootstrapNodes())
	require.Len(t, d.cfg.addCallbacks, 1)
	require.Len(t, d.cfg.removeCallbacks, 1)
}

func TestStartRoutingRequiresNetwork(t *testing.T) {
	d := NewDHTable(context.Background(), RoutingStore(memStore()))
	require.Panics(t, func() { _, _ = d.StartRouting(newHost(t)) })
}

func TestStartRoutingAndClose(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var (
		mx             sync.Mutex
		added, removed []peer.ID
	)
	d := NewDHTable(ctx,
		Network("testnet"),
		RoutingStore(memStore()),
		// a nil entry alongside a real one exercises the nil guard in the loop
		AddPeerCallbacks(nil, func(id warpnet.WarpPeerID) {
			mx.Lock()
			added = append(added, id)
			mx.Unlock()
		}),
		RemovePeerCallbacks(nil, func(id warpnet.WarpPeerID) {
			mx.Lock()
			removed = append(removed, id)
			mx.Unlock()
		}),
	)

	host := newHost(t)
	routing, err := d.StartRouting(host)
	require.NoError(t, err)
	require.NotNil(t, routing)

	// The routing table owns when these fire; invoke the installed hooks
	// directly so the fan-out to the configured callbacks is covered without
	// depending on DHT server-mode negotiation.
	other := newHost(t)
	d.dht.RoutingTable().PeerAdded(other.ID())
	d.dht.RoutingTable().PeerRemoved(other.ID())

	mx.Lock()
	require.Equal(t, []peer.ID{other.ID()}, added)
	require.Equal(t, []peer.ID{other.ID()}, removed)
	mx.Unlock()

	// An isolated node has no closest peers; the call must still be safe.
	require.Empty(t, d.ClosestPeers())
	require.NotNil(t, d.FindProvidersAsync(ctx, cid.Undef, 1))

	d.Close()
}

func TestStartRoutingWithoutCallbacks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
	_, err := d.StartRouting(newHost(t))
	require.NoError(t, err)
	t.Cleanup(d.Close)

	require.Empty(t, d.BootstrapNodes())
}

func TestBootstrapSkipsSelfAndTolerantOfDeadPeers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	host := newHost(t)
	unreachable := newHost(t)
	unreachableInfo := warpnet.WarpAddrInfo{ID: unreachable.ID(), Addrs: unreachable.Addrs()}
	require.NoError(t, unreachable.Close())

	d := NewDHTable(ctx,
		Network("testnet"),
		RoutingStore(memStore()),
		BootstrapNodes(
			// this node itself — skipped rather than dialled
			warpnet.WarpAddrInfo{ID: host.ID(), Addrs: host.Addrs()},
			// a peer that is gone: the ping fails without a peer-id mismatch
			unreachableInfo,
		),
	)

	_, err := d.StartRouting(host)
	require.NoError(t, err)
	t.Cleanup(d.Close)

	// Run the bootstrap walk synchronously so the assertions below don't race
	// the background goroutine StartRouting already launched.
	d.bootstrapDHT()

	require.Len(t, d.BootstrapNodes(), 2)
	require.NotEmpty(t, host.Peerstore().Addrs(unreachableInfo.ID),
		"a bootstrap peer's addresses are pinned even when it is unreachable")
}

func TestDefaultCallbacksAreSafe(t *testing.T) {
	require.NotPanics(t, func() {
		defaultNodeAddedCallback("peer-1")
		defaultNodeRemovedCallback("peer-1")
	})
}

func TestStartRendezvousStopsOnSignals(t *testing.T) {
	t.Run("nil table returns immediately", func(t *testing.T) {
		var d *distributedHashTable
		d.startRendezvous(nil)

		started := NewDHTable(context.Background(), Network("testnet"))
		started.startRendezvous(nil)
	})

	t.Run("a cancelled context aborts the wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
		_, err := d.StartRouting(newHost(t))
		require.NoError(t, err)
		t.Cleanup(d.Close)

		cancel()
		d.startRendezvous(make(chan struct{})) // never closed: only ctx can end this
	})

	t.Run("a stopped table aborts the wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
		_, err := d.StartRouting(newHost(t))
		require.NoError(t, err)

		// Close is what closes stopChan in production, and it also drains the
		// bootstrap goroutine before tearing the table down.
		d.Close()
		d.startRendezvous(make(chan struct{}))
	})
}

func TestAdvertiseAndFindPeersOnAnEmptyTable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
	_, err := d.StartRouting(newHost(t))
	require.NoError(t, err)
	t.Cleanup(d.Close)

	rd := drouting.NewRoutingDiscovery(d.dht)
	ns := rendezvousNamespace("testnet")

	// An empty routing table has nowhere to store the record: advertise is a
	// no-op and the peer query yields nothing rather than blocking.
	_, err = d.advertise(rd, ns)
	require.ErrorIs(t, err, errEmptyRoutingTable)
	d.findPeers(rd, ns, d.dht.Host().ID())
}

type router struct {
	providers  []peer.AddrInfo
	provideErr error
}

func (r router) Provide(context.Context, cid.Cid, bool) error { return r.provideErr }

func (r router) FindProvidersAsync(context.Context, cid.Cid, int) <-chan peer.AddrInfo {
	ch := make(chan peer.AddrInfo, len(r.providers))
	for _, p := range r.providers {
		ch <- p
	}
	close(ch)
	return ch
}

func TestAdvertiseReturnsHowLongTheRecordStands(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
	_, err := d.StartRouting(newHost(t))
	require.NoError(t, err)
	t.Cleanup(d.Close)

	other := newHost(t)
	_, _ = d.dht.RoutingTable().TryAddPeer(other.ID(), true, false)
	ns := rendezvousNamespace("testnet")

	ttl, err := d.advertise(drouting.NewRoutingDiscovery(router{}), ns)
	require.NoError(t, err)
	require.Equal(t, 3*time.Hour, ttl, "a stored record is not advertised again until it runs out")

	_, err = d.advertise(drouting.NewRoutingDiscovery(router{provideErr: errors.New("no peer took it")}), ns)
	require.Error(t, err)
}

func TestFindPeersHandsDiscoveryOnlyPeersItIsNotConnectedTo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	connected, unconnected, floored := newHost(t), newHost(t), newHost(t)
	found := &admissions{peers: map[peer.ID]bool{}}
	d := NewDHTable(ctx,
		Network("testnet"),
		RoutingStore(memStore()),
		Ratings(refusing{floored.ID().String(): true}),
		AddPeerCallbacks(found.add),
	)
	host := newHost(t)
	_, err := d.StartRouting(host)
	require.NoError(t, err)
	t.Cleanup(d.Close)
	connectHosts(t, host, connected)

	rd := drouting.NewRoutingDiscovery(router{providers: []peer.AddrInfo{
		{ID: connected.ID(), Addrs: connected.Addrs()},
		{ID: unconnected.ID(), Addrs: unconnected.Addrs()},
		{ID: floored.ID(), Addrs: floored.Addrs()},
	}})
	d.findPeers(rd, rendezvousNamespace("testnet"), host.ID())

	require.True(t, found.has(unconnected.ID()), "a provider this node has no connection to is news")
	require.False(t, found.has(connected.ID()), "a connected provider is not")
	require.False(t, found.has(floored.ID()), "nor one the rating keeps out of the DHT")
}

func TestCloseIsNilSafeAndIdempotent(t *testing.T) {
	var d *distributedHashTable
	require.NotPanics(t, d.Close)

	unstarted := NewDHTable(context.Background(), Network("testnet"))
	require.NotPanics(t, unstarted.Close)
}

func TestBootstrapDHTIsNilSafe(t *testing.T) {
	var d *distributedHashTable
	require.NotPanics(t, d.bootstrapDHT)

	unstarted := NewDHTable(context.Background(), Network("testnet"))
	require.NotPanics(t, unstarted.bootstrapDHT)
}

// TestStartRendezvousAdvertisesAndStops drives the rendezvous loop once the
// bootstrap signal is in: it advertises, queries for peers, and then exits on
// the stop channel.
func TestStartRendezvousAdvertisesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	d := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
	_, err := d.StartRouting(newHost(t))
	require.NoError(t, err)

	// a peer in the routing table takes advertise past its "nowhere to store
	// the record" guard
	other := newHost(t)
	d.dht.Host().Peerstore().AddAddrs(other.ID(), other.Addrs(), time.Hour)
	_, _ = d.dht.RoutingTable().TryAddPeer(other.ID(), true, false)

	bootstrapped := make(chan struct{})
	close(bootstrapped)

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.startRendezvous(bootstrapped)
	}()

	// the first advertise/findPeers pass runs before the ticker; stop the loop
	// as soon as it is under way
	time.Sleep(200 * time.Millisecond)
	d.Close()

	select {
	case <-done:
	case <-time.After(90 * time.Second):
		t.Fatal("the rendezvous loop did not stop")
	}

	// already torn down: a second Close is a no-op rather than a double close
	require.NotPanics(t, d.Close)
}

// The desktop app stops the node twice - logout stops it, then the wails
// shutdown hook stops it again - so a second close must be a no-op.
func TestCloseIsIdempotent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	table := NewDHTable(ctx, Network("testnet"), RoutingStore(memStore()))
	_, err := table.StartRouting(newHost(t))
	require.NoError(t, err)

	table.Close()
	table.Close()
	table.Close()
}

// A node behind NAT must reserve a slot on a relay that shows up after it
// started, while its only bootstrap relay is out of reach.
func TestRelayPeerSourceStreamsRelaysFoundLater(t *testing.T) {
	unreachable := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")
	d := NewDHTable(t.Context(),
		Network("testnet"),
		RoutingStore(memStore()),
		BootstrapNodes(warpnet.WarpAddrInfo{ID: unreachable}),
	)
	t.Cleanup(d.Close)
	natted, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Routing(d.StartRouting),
		libp2p.ForceReachabilityPrivate(),
		warpnet.EnableAutoRelayWithPeerSource(d.RelayPeerSource, d.BootstrapNodes(), ""),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = natted.Close() })

	member := newHost(t)
	relay, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })

	for _, h := range []warpnet.P2PNode{member, relay} {
		require.NoError(t, natted.Connect(t.Context(), peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()}))
	}

	require.Eventually(t, func() bool {
		return natted.ConnManager().IsProtected(relay.ID(), "autorelay")
	}, 30*time.Second, 100*time.Millisecond)
	require.False(t, natted.ConnManager().IsProtected(member.ID(), "autorelay"))
}
