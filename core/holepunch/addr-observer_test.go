// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package holepunch

import (
	"context"
	"net"
	"testing"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	alog "github.com/anacrolix/log"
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

func newLocalMainlineNode(t *testing.T) string {
	t.Helper()
	conn, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)
	cfg := btdht.NewDefaultServerConfig()
	cfg.Conn = conn
	cfg.NoSecurity = true
	cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
	cfg.StartingNodes = func() ([]btdht.Addr, error) { return nil, nil }
	s, err := btdht.NewServer(cfg)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	return conn.LocalAddr().String()
}

func TestAddrObserverStartsFromGlobalBootstrap(t *testing.T) {
	require.ElementsMatch(t, btdht.DefaultGlobalBootstrapHostPorts, newAddrObserver().ObserveTargets(64))
}

func TestAddrObserverAddsTheNodesAReplyNames(t *testing.T) {
	o := newAddrObserver("11.0.0.1:6881")
	o.addTargets(krpc.CompactIPv4NodeInfo{
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 2), Port: 6882}},
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 1), Port: 6881}},
		{Addr: krpc.NodeAddr{IP: net.IPv4(11, 0, 0, 3), Port: 0}},
	})
	require.ElementsMatch(t, []string{"11.0.0.1:6881", "11.0.0.2:6882"}, o.ObserveTargets(64), "known and portless nodes are skipped")
}
