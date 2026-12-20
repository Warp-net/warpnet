// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"testing"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/stretchr/testify/require"
)

func TestObservedAddrIsTheAddressTheNodeSaw(t *testing.T) {
	nodes := newLocalDHT(t, 1)
	local, observed, err := NewAddrObserver(nodes...).ObservedAddr(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", observed.Addr().String())
	require.Equal(t, local.Port(), observed.Port(), "no NAT on loopback")
}

func TestAddrObserverStartsFromGlobalBootstrap(t *testing.T) {
	require.ElementsMatch(t, btdht.DefaultGlobalBootstrapHostPorts, NewAddrObserver().Targets(64))
}

func TestAddrObserverAddsTheNodesAReplyNames(t *testing.T) {
	nodes := newLocalDHT(t, 4)
	r := NewAddrObserver(nodes[0])
	_, _, err := r.ObservedAddr(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Greater(t, len(r.Targets(64)), 1)
}
