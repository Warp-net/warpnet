// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"net"
	"testing"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/stretchr/testify/require"
)

func TestObservedAddrIsTheAddressTheNodeSaw(t *testing.T) {
	nodes := newLocalDHT(t, 1)
	local, observed, err := NewAddrObserver(nodes...).ObserveAddr(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", observed.Addr().String())
	require.Equal(t, local.Port(), observed.Port(), "no NAT on loopback")
}

func TestAddrObserverStartsFromGlobalBootstrap(t *testing.T) {
	require.ElementsMatch(t, btdht.DefaultGlobalBootstrapHostPorts, NewAddrObserver().Targets(64))
}

func TestAddrObserverAddsTheNodesAReplyNames(t *testing.T) {
	o := NewAddrObserver("11.0.0.1:6881")
	o.addTargets(krpc.CompactIPv4NodeInfo{
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 2), Port: 6882}},
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 1), Port: 6881}},
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 3), Port: 0}},
	})
	require.ElementsMatch(t, []string{"11.0.0.1:6881", "11.0.0.2:6882"}, o.Targets(64), "known and portless nodes are skipped")
}
