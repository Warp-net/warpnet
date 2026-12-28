// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package node_test

import (
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/require"
)

func TestNodeKeepsRelayingWhenItsReachabilityChanges(t *testing.T) {
	relayNode := newRelayTestNode(t)
	reserved, dialer := newPlainHost(t), newPlainHost(t)
	relayInfo := peer.AddrInfo{ID: relayNode.Node().ID(), Addrs: relayNode.Node().Addrs()}
	require.NoError(t, reserved.Connect(t.Context(), relayInfo))
	_, err := client.Reserve(t.Context(), reserved, relayInfo)
	require.NoError(t, err)

	emitter, err := relayNode.Node().EventBus().Emitter(new(event.EvtLocalReachabilityChanged))
	require.NoError(t, err)
	t.Cleanup(func() { _ = emitter.Close() })
	for _, r := range []network.Reachability{network.ReachabilityPublic, network.ReachabilityPrivate} {
		require.NoError(t, emitter.Emit(event.EvtLocalReachabilityChanged{Reachability: r}))
		time.Sleep(200 * time.Millisecond)
	}

	require.True(t, warpnet.IsRelay(relayNode.Node().Mux().Protocols()))
	circuit := ma.StringCast(relayInfo.Addrs[0].String() + "/p2p/" + relayInfo.ID.String() + "/p2p-circuit")
	require.NoError(t, dialThroughRelay(dialer, circuit, reserved.ID()))
}
