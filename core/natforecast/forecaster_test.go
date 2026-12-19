// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package natforecast

import (
	"context"
	"net"
	"testing"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	alog "github.com/anacrolix/log"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func newDHTNodes(t *testing.T, n int) []string {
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
	nodes := newDHTNodes(t, 1)
	p := &krpcProber{}
	o, err := p.Probe(context.Background(), nodes[0])
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", o.ExtIP.String())
	require.Equal(t, o.LocalPort, o.ExtPort, "no NAT on loopback")
	require.Equal(t, nodes[0], o.Dest)
}

func TestProbeTargetsNeedNodes(t *testing.T) {
	p := &krpcProber{}
	_, err := p.ProbeTargets(context.Background(), 8)
	require.ErrorIs(t, err, errNoTargets)

	p.setTargets([]string{"a:1", "b:2", "c:3"})
	targets, err := p.ProbeTargets(context.Background(), 2)
	require.NoError(t, err)
	require.Len(t, targets, 2)
}

func TestPredictNothingWithoutSymmetricNAT(t *testing.T) {
	f := New(context.Background(), 4001)
	t.Cleanup(f.Close)
	require.Empty(t, f.Predict(context.Background(), newDHTNodes(t, 8)), "a port-preserving mapping needs no forecast")
	fc := f.forecast(time.Now())
	require.Equal(t, 8, fc.Observations, "the probes reached the model")
}

func TestNilForecaster(t *testing.T) {
	var f *Forecaster
	require.Nil(t, f.Predict(context.Background(), nil))
	require.NoError(t, f.Run(nil))
	f.Close()
}
