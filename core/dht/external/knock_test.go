// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/bep44"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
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
	limiter := btdht.DefaultSendLimiter
	btdht.DefaultSendLimiter = rate.NewLimiter(rate.Inf, 0)
	t.Cleanup(func() { btdht.DefaultSendLimiter = limiter })
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	privA, pubA := newPeerKey(t)
	privB, pubB := newPeerKey(t)
	// a node without an address holds its knock back for addrsWait
	addrsA := func() []string { return []string{"/ip4/11.0.0.11/tcp/4001"} }
	addrsB := func() []string { return []string{"/ip4/11.0.0.12/tcp/4001"} }
	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...), Addrs(addrsA))
	b := NewMainline(ctx, privB, Network("natlab"), Bootstrap(bootstrap...), Addrs(addrsB))
	require.NoError(t, a.Start())
	require.NoError(t, b.Start())
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)

	var onBoard []Peer
	require.Eventually(t, func() bool {
		onBoard = a.FindPeers(ctx)
		return len(onBoard) > 0
	}, 30*time.Second, 100*time.Millisecond, "A finds B on the board")
	require.Equal(t, pubB, onBoard[0].Key)

	found, err := a.FindPeer(ctx, pubB)
	require.NoError(t, err)
	require.Equal(t, Peer{Key: pubB, Addrs: addrsB()}, found)

	require.NoError(t, a.Knock(ctx, pubB))
	require.ErrorIs(t, a.Knock(ctx, pubB), errKnockedRecently)

	knocks := b.Knocks(ctx)
	require.Len(t, knocks, 1)
	require.Equal(t, Peer{Key: pubA, Addrs: addrsA()}, knocks[0])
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
