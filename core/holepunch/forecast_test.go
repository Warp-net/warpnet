// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package holepunch

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	btdht "github.com/anacrolix/dht/v2"
	alog "github.com/anacrolix/log"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func newMainlineNodes(t *testing.T, n int) []string {
	t.Helper()
	addrs := make([]string, 0, n)
	for range n {
		conn, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
		require.NoError(t, err)
		cfg := btdht.NewDefaultServerConfig()
		cfg.Conn = conn
		cfg.NoSecurity = true
		cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
		cfg.StartingNodes = func() ([]btdht.Addr, error) { return nil, nil }
		cfg.SendLimiter = rate.NewLimiter(rate.Inf, 0)
		s, err := btdht.NewServer(cfg)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		addrs = append(addrs, conn.LocalAddr().String())
	}
	return addrs
}

func TestProbeReadsTheAddressTheNodeSaw(t *testing.T) {
	nodes := newMainlineNodes(t, 1)
	o, err := newMainlineProber(nodes).Probe(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", o.ExtIP.String())
	require.Equal(t, o.LocalPort, o.ExtPort, "no NAT on loopback")
	require.Equal(t, nodes[0], o.Dest)
}

func TestProberStartsFromGlobalBootstrap(t *testing.T) {
	targets, err := newMainlineProber(nil).ProbeTargets(context.Background(), 64)
	require.NoError(t, err)
	require.ElementsMatch(t, btdht.DefaultGlobalBootstrapHostPorts, targets)
}

func TestForecastSkipsNATWithoutSymmetricMapping(t *testing.T) {
	f := newPortForecast(context.Background(), 4001, newMainlineNodes(t, 8))
	t.Cleanup(f.svc.Close)
	f.predict(context.Background())
	require.Empty(t, f.current(), "a port-preserving mapping needs no forecast")
	require.Equal(t, 8, f.best(time.Now()).Observations, "the probes reached the model")
}

func TestForecastExpiresWithThePunch(t *testing.T) {
	f := &portForecast{}
	a, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/20001")
	require.NoError(t, err)
	f.addrs, f.at = []warpnet.WarpAddress{a}, time.Now()
	require.Len(t, f.current(), 1)
	f.at = time.Now().Add(-punchWindow - time.Second)
	require.Empty(t, f.current())
}

func TestAddrsFactoryAddsTheForecast(t *testing.T) {
	own, err := warpnet.NewMultiaddr("/ip4/10.0.0.2/tcp/4001")
	require.NoError(t, err)
	require.Equal(t, []warpnet.WarpAddress{own}, NewHolePuncher(context.Background()).AddrsFactory([]warpnet.WarpAddress{own}))

	predicted, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/20001")
	require.NoError(t, err)
	h := NewHolePuncher(context.Background())
	h.forecast = &portForecast{addrs: []warpnet.WarpAddress{predicted}, at: time.Now()}
	require.Equal(t, []warpnet.WarpAddress{own, predicted}, h.AddrsFactory([]warpnet.WarpAddress{own}))
}

func TestPunchWaitsForProbesInFlight(t *testing.T) {
	f := newPortForecast(context.Background(), 4001, newMainlineNodes(t, 8))
	t.Cleanup(f.svc.Close)
	f.probing.Lock() // a series in flight
	done := make(chan struct{})
	go func() { f.predict(context.Background()); close(done) }()
	select {
	case <-done:
		t.Fatal("a forecast returned while a series was probing")
	case <-time.After(200 * time.Millisecond):
	}
	f.probing.Unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the forecast never ran after the series")
	}
}
