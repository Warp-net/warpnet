// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/stretchr/testify/require"
)

type countingServer struct {
	*btdht.Server

	gets atomic.Int64
}

func (s *countingServer) Get(ctx context.Context, addr btdht.Addr, target bep44.Target, seq *int64, rl btdht.QueryRateLimiting) btdht.QueryResult {
	s.gets.Add(1)
	return s.Server.Get(ctx, addr, target, seq, rl)
}

func TestMainlineRecordBoardAndKnock(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	privA, pubA := newPeerKey(t)
	privB, pubB := newPeerKey(t)
	addrsB := func(net.IP) []string { return []string{"/ip4/11.0.0.12/tcp/4001"} }
	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...))
	b := NewMainline(ctx, privB, Network("natlab"), Bootstrap(bootstrap...), Addrs(addrsB))
	require.NoError(t, a.Start())
	require.NoError(t, b.Start())
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)

	var onBoard []Peer
	require.Eventually(t, func() bool {
		onBoard = a.FindPeers(ctx)
		return len(onBoard) > 0
	}, 30*time.Second, 500*time.Millisecond, "A finds B on the board")
	require.Equal(t, pubB, onBoard[0].Key)

	found, err := a.FindPeer(ctx, pubB)
	require.NoError(t, err)
	require.Equal(t, Peer{Key: pubB, Addrs: addrsB(nil), IsPublic: true, IsPunchable: true}, found)

	require.NoError(t, a.Knock(ctx, pubB, nil))
	require.ErrorIs(t, a.Knock(ctx, pubB, nil), errKnockedRecently)

	knocks := b.Knocks(ctx)
	require.Len(t, knocks, 1)
	require.Equal(t, pubA, knocks[0].Key)
	require.Empty(t, b.Knocks(ctx), "a knock already read is not returned again")

	require.NotEmpty(t, a.Nodes())
}

func TestFindPeerSharesConcurrentLookupsAndCachesNotFound(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	priv, _ := newPeerKey(t)
	m := NewMainline(context.Background(), priv, Network("natlab"))
	server := &countingServer{Server: newClient(t, bootstrap)}
	m.server = server
	m.isRunning.Store(true)

	_, single := newPeerKey(t)
	_, err := m.FindPeer(context.Background(), single)
	require.ErrorIs(t, err, errValueNotFound)
	singleGets := server.gets.Swap(0)
	require.Positive(t, singleGets)

	_, missing := newPeerKey(t)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			_, err := m.FindPeer(context.Background(), missing)
			require.ErrorIs(t, err, errValueNotFound)
		})
	}
	wg.Wait()
	require.Less(t, server.gets.Swap(0), 2*singleGets, "concurrent lookups of one peer share a traversal")

	_, err = m.FindPeer(context.Background(), missing)
	require.ErrorIs(t, err, errValueNotFound)
	require.Zero(t, server.gets.Load(), "a recent miss is answered from the cache")
}

func setNAT(t *testing.T, m *mainline, nat natType) {
	t.Helper()
	require.Eventually(t, func() bool { return m.externalNAT() != natUnknown }, 30*time.Second, 100*time.Millisecond)
	m.mx.Lock()
	m.external = externalAddr{ip: net.ParseIP("11.0.1.1"), nat: nat}
	m.mx.Unlock()
}

func TestKnockCarriesForecastOfSymmetricNAT(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	forecast := []string{"/ip4/11.0.1.1/tcp/20001", "/ip4/11.0.1.1/tcp/20002"}
	var (
		mx    sync.Mutex
		steps []string
		nodes []string
	)
	step := func(s string) {
		mx.Lock()
		defer mx.Unlock()
		steps = append(steps, s)
	}
	predict := func(_ context.Context, n []string) []string {
		step("predict")
		mx.Lock()
		nodes = n
		mx.Unlock()
		return forecast
	}
	privA, _ := newPeerKey(t)
	privB, pubB := newPeerKey(t)
	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...), Predict(predict))
	b := NewMainline(ctx, privB, Network("natlab"), Bootstrap(bootstrap...), Predict(predict))
	require.NoError(t, a.Start())
	require.NoError(t, b.Start())
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	setNAT(t, a, natSymmetric)
	setNAT(t, b, natSymmetric)

	require.NoError(t, a.Knock(ctx, pubB, func() { step("ready") }))
	require.Equal(t, []string{"predict", "ready"}, steps, "the punch starts after the forecast")
	require.NotEmpty(t, nodes, "the forecast probes the nodes of the table")

	knocks := b.Knocks(ctx)
	require.Len(t, knocks, 1)
	require.Equal(t, forecast, knocks[0].Addrs[:len(forecast)])
	require.True(t, knocks[0].KnockBack, "a symmetric node answers with its own forecast")
}

func TestKnockSkipsForecastOutsideSymmetricNAT(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var called atomic.Bool
	predict := func(context.Context, []string) []string { called.Store(true); return nil }
	privA, _ := newPeerKey(t)
	privB, pubB := newPeerKey(t)
	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...), Predict(predict))
	b := NewMainline(ctx, privB, Network("natlab"), Bootstrap(bootstrap...), Predict(predict))
	require.NoError(t, a.Start())
	require.NoError(t, b.Start())
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	setNAT(t, a, natPreserved)
	setNAT(t, b, natPreserved)

	require.NoError(t, a.Knock(ctx, pubB, nil))
	require.False(t, called.Load())
	knocks := b.Knocks(ctx)
	require.Len(t, knocks, 1)
	require.False(t, knocks[0].KnockBack)
}

func TestRepeatedKnockWaitsForForecast(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	release := make(chan struct{})
	predicting := make(chan struct{})
	predict := func(context.Context, []string) []string {
		close(predicting)
		<-release
		return nil
	}
	privA, _ := newPeerKey(t)
	_, pubB := newPeerKey(t)
	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...), Predict(predict))
	require.NoError(t, a.Start())
	t.Cleanup(a.Close)
	setNAT(t, a, natSymmetric)

	go func() { _ = a.Knock(ctx, pubB, nil) }()
	<-predicting
	var ready atomic.Bool
	done := make(chan error, 1)
	go func() { done <- a.Knock(ctx, pubB, func() { ready.Store(true) }) }()
	time.Sleep(200 * time.Millisecond)
	require.False(t, ready.Load(), "a repeated knock does not punch before the forecast")
	close(release)
	require.ErrorIs(t, <-done, errKnockedRecently)
	require.True(t, ready.Load())
}
