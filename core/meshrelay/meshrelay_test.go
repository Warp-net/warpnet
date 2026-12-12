// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package meshrelay

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/backoff"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/require"
)

type stubNode struct {
	host      host.Host
	connected []peer.ID
	connectFn func(peer.AddrInfo) error
}

func (s *stubNode) Node() warpnet.P2PNode { return s.host }

func (s *stubNode) Connect(info peer.AddrInfo) error {
	s.connected = append(s.connected, info.ID)
	if s.connectFn != nil {
		return s.connectFn(info)
	}
	return s.host.Connect(context.Background(), info)
}

type stubPuncher struct {
	punched []peer.ID
	err     error
}

func (s *stubPuncher) Start() error { return nil }
func (s *stubPuncher) Close() error { return nil }

func (s *stubPuncher) Punch(_ context.Context, p peer.ID) error {
	s.punched = append(s.punched, p)
	return s.err
}

func newHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func newService(t *testing.T, connectFn func(peer.AddrInfo) error, punchErr error) (*MeshRelay, *stubNode, *stubPuncher, *[]peer.ID) {
	t.Helper()
	var handed []peer.ID
	m := NewMeshRelay(context.Background(), func(info warpnet.WarpAddrInfo) {
		handed = append(handed, info.ID)
	}, "", 1)
	node := &stubNode{host: newHost(t), connectFn: connectFn}
	relay := &stubPuncher{err: punchErr}
	m.service.node = node
	m.service.relay = relay
	return m, node, relay, &handed
}

func TestHandlePeerFoundPunchesWhenConnectFails(t *testing.T) {
	m, node, relay, handed := newService(t, func(peer.AddrInfo) error { return errors.New("no addresses") }, nil)

	m.service.HandlePeerFound(peer.AddrInfo{ID: "peer-1"})

	require.Equal(t, []peer.ID{"peer-1"}, node.connected)
	require.Equal(t, []peer.ID{"peer-1"}, relay.punched)
	require.Equal(t, []peer.ID{"peer-1"}, *handed)
}

func TestHandlePeerFoundStopsWhenPunchFails(t *testing.T) {
	m, _, relay, handed := newService(t, func(peer.AddrInfo) error { return errors.New("no addresses") }, errors.New("no ack"))

	m.service.HandlePeerFound(peer.AddrInfo{ID: "peer-1"})

	require.Equal(t, []peer.ID{"peer-1"}, relay.punched)
	require.Empty(t, *handed)
}

func TestHandlePeerFoundSkipsBackoffedPeer(t *testing.T) {
	m, _, relay, handed := newService(t, func(peer.AddrInfo) error { return backoff.ErrBackoffEnabled }, nil)

	m.service.HandlePeerFound(peer.AddrInfo{ID: "peer-1"})

	require.Empty(t, relay.punched)
	require.Empty(t, *handed)
}

func TestHandlePeerFoundDoesNotPunchDirectPeer(t *testing.T) {
	m, node, relay, handed := newService(t, nil, nil)
	remote := newHost(t)
	info := peer.AddrInfo{ID: remote.ID(), Addrs: remote.Addrs()}
	node.host.Peerstore().AddAddrs(info.ID, info.Addrs, time.Hour)

	m.service.HandlePeerFound(peer.AddrInfo{ID: remote.ID()})
	require.Empty(t, relay.punched)
	require.Equal(t, []peer.ID{remote.ID()}, *handed)

	m.service.HandlePeerFound(peer.AddrInfo{ID: remote.ID()})
	require.Len(t, node.connected, 1)
	require.Empty(t, relay.punched)
}

func TestHandlePeerFoundGuards(t *testing.T) {
	var svc *meshRelayDiscoveryService
	require.NotPanics(t, func() { svc.HandlePeerFound(peer.AddrInfo{ID: "peer-1"}) })

	m := NewMeshRelay(context.Background(), nil, "", 1)
	require.NotPanics(t, func() { m.service.HandlePeerFound(peer.AddrInfo{ID: "peer-1"}) })
}

func TestStartWithoutDeviceIsDisabled(t *testing.T) {
	m := NewMeshRelay(context.Background(), nil, "", 1)
	m.Start(&stubNode{host: newHost(t)})
	require.False(t, m.isRunning.Load())
	require.NotPanics(t, m.Close)
}

func TestStartWithMissingDeviceStops(t *testing.T) {
	m := NewMeshRelay(context.Background(), nil, "/dev/warpnet-no-such-board", 1)
	m.Start(&stubNode{host: newHost(t)})
	require.Eventually(t, func() bool { return !m.isRunning.Load() }, 5*time.Second, 10*time.Millisecond)
	require.NotPanics(t, m.Close)
}

func TestStartAndCloseAreNilSafe(t *testing.T) {
	var m *MeshRelay
	require.NotPanics(t, func() { m.Start(nil) })
	require.NotPanics(t, m.Close)
}
