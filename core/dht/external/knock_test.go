// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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

	var found Peer
	require.Eventually(t, func() bool {
		p, err := a.FindPeer(ctx, pubB)
		found = p
		return err == nil
	}, 30*time.Second, 200*time.Millisecond, "B publishes its address record")
	require.Equal(t, Peer{Key: pubB, Addrs: addrsB(nil), IsPublic: true, IsPunchable: true}, found)

	var onBoard []Peer
	require.Eventually(t, func() bool {
		onBoard = a.FindPeers(ctx)
		return len(onBoard) > 0
	}, 30*time.Second, 500*time.Millisecond, "A finds B on the board")
	require.Equal(t, pubB, onBoard[0].Key)

	require.NoError(t, a.Knock(ctx, pubB))
	require.ErrorIs(t, a.Knock(ctx, pubB), errKnockedRecently)

	knocks := b.Knocks(ctx)
	require.Len(t, knocks, 1)
	require.Equal(t, pubA, knocks[0].Key)
	require.Empty(t, b.Knocks(ctx), "a knock already read is not returned again")

	require.NotEmpty(t, a.Nodes())
}
