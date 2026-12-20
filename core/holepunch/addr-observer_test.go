// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package holepunch

import (
	"context"
	"net"
	"testing"

	"github.com/Warp-net/warpnet/core/dht"
	"github.com/stretchr/testify/require"
)

func TestObservedAddrIsTheAddressTheNodeSaw(t *testing.T) {
	nodes := []string{newLocalMainlineNode(t), newLocalMainlineNode(t)}
	o := newAddrObserver(nodes...)
	t.Cleanup(o.Close)
	local, observed, err := o.ObserveAddr(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", observed.Addr().String())
	require.Equal(t, local.Port(), observed.Port(), "no NAT on loopback")
	local2, _, err := o.ObserveAddr(context.Background(), nodes[1])
	require.NoError(t, err)
	require.Equal(t, local, local2, "every probe goes out of one socket")
}

// newLocalMainlineNode answers find_node with the address the query came
// from (BEP 42) and no nodes.
func newLocalMainlineNode(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, maxReplySize)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			var query dht.MainlineMsg
			if dht.UnmarshalMainline(buf[:n], &query) != nil {
				continue
			}
			reply, err := dht.MarshalMainline(dht.MainlineMsg{
				T: query.T, Y: dht.MainlineResponse, R: &dht.MainlineReturn{},
				IP: dht.MainlineNodeAddr{IP: from.IP, Port: from.Port},
			})
			if err == nil {
				_, _ = conn.WriteToUDP(reply, from)
			}
		}
	}()
	return conn.LocalAddr().String()
}

func TestAddrObserverStartsFromGlobalBootstrap(t *testing.T) {
	require.ElementsMatch(t, dht.MainlineBootstrapNodes(), newAddrObserver().ObserveTargets(64))
}

func TestAddrObserverAddsTheNodesAReplyNames(t *testing.T) {
	o := newAddrObserver("11.0.0.1:6881")
	o.addTargets(dht.MainlineNodes{
		{Addr: dht.MainlineNodeAddr{IP: net.IPv4(11, 0, 0, 2), Port: 6882}},
		{Addr: dht.MainlineNodeAddr{IP: net.IPv4(11, 0, 0, 1), Port: 6881}},
		{Addr: dht.MainlineNodeAddr{IP: net.IPv4(11, 0, 0, 3), Port: 0}},
	})
	require.ElementsMatch(t, []string{"11.0.0.1:6881", "11.0.0.2:6882"}, o.ObserveTargets(64), "known and portless nodes are skipped")
}
