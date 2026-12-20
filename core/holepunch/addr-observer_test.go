// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package holepunch

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/Warp-net/warpnet/core/dht"
	"github.com/stretchr/testify/require"
)

// loopbackObserve sees every query come from the socket it was sent from.
func loopbackObserve(conn *net.UDPConn, _ *net.UDPAddr) (netip.AddrPort, []string, error) {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort(), []string{"11.0.0.2:6882"}, nil
}

func TestProbesOfASeriesShareOneSocket(t *testing.T) {
	o := newAddrObserver("11.0.0.1:6881")
	o.observe = loopbackObserve
	t.Cleanup(o.Close)
	local, observed, err := o.ObserveAddr(context.Background(), "11.0.0.1:6881")
	require.NoError(t, err)
	require.Equal(t, local, observed)
	local2, _, err := o.ObserveAddr(context.Background(), "11.0.0.2:6882")
	require.NoError(t, err)
	require.Equal(t, local, local2, "every probe of a series goes out of one socket")

	o.lastProbe = o.lastProbe.Add(-seriesIdle - 1)
	local3, _, err := o.ObserveAddr(context.Background(), "11.0.0.1:6881")
	require.NoError(t, err)
	require.NotEqual(t, local, local3, "a new series takes a new socket")
}

func TestAddrObserverStartsFromGlobalBootstrap(t *testing.T) {
	require.ElementsMatch(t, dht.MainlineBootstrapNodes(), newAddrObserver().ObserveTargets(64))
}

func TestAddrObserverAddsTheNodesAReplyNames(t *testing.T) {
	o := newAddrObserver("11.0.0.1:6881")
	o.observe = loopbackObserve
	t.Cleanup(o.Close)
	for range 2 {
		_, _, err := o.ObserveAddr(context.Background(), "11.0.0.1:6881")
		require.NoError(t, err)
	}
	require.ElementsMatch(t, []string{"11.0.0.1:6881", "11.0.0.2:6882"}, o.ObserveTargets(64), "a node named twice is one target")
}
