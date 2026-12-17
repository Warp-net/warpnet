// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/stretchr/testify/require"
)

func newTestNode(t *testing.T) (warpnet.P2PNode, ed25519.PrivateKey) {
	t.Helper()
	priv, _ := newPeerKey(t)
	psk := sha256.Sum256([]byte("natlab"))
	opts := append([]warpnet.WarpOption{
		warpnet.WarpIdentity(priv),
		warpnet.NewWarpPrivateNetworkOption(warpnet.PSK(psk[:])),
		warpnet.NewListenAddrStringsOption("/ip4/127.0.0.1/tcp/0"),
	}, warpnet.CommonOptions...)
	host, err := warpnet.NewP2PNode(opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.Close() })
	return host, priv
}

func TestMainlineBoardKnockAndMailbox(t *testing.T) {
	bootstrap := newLocalDHT(t, minTableNodes)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	hostA, privA := newTestNode(t)
	hostB, privB := newTestNode(t)

	a := NewMainline(ctx, privA, Network("natlab"), Bootstrap(bootstrap...), TraceFile(t.TempDir()+"/a.csv"))
	b := NewMainline(ctx, privB, Network("natlab"), Bootstrap(bootstrap...))
	require.NoError(t, a.Start(hostA.Network()))
	require.NoError(t, b.Start(hostB.Network()))
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)

	pubB := publicKeyBytes(privB.Public().(ed25519.PublicKey))
	require.Eventually(t, func() bool {
		return traverse(ctx, a.server, pubB, a.addrSalt()).value != nil
	}, 30*time.Second, 200*time.Millisecond, "B publishes its address record")

	var found []warpnet.WarpAddrInfo
	require.Eventually(t, func() bool {
		found = a.FindPeers(ctx)
		return len(found) > 0
	}, 30*time.Second, 500*time.Millisecond, "A finds B on the board")
	require.Equal(t, hostB.ID(), found[0].ID)

	info, err := a.FindPeer(ctx, hostB.ID())
	require.NoError(t, err)
	require.Equal(t, hostB.ID(), info.ID)
	require.True(t, isDirectlyConnected(hostA.Network(), hostB.ID()))
	_, err = a.FindPeer(ctx, hostB.ID())
	require.ErrorIs(t, err, errKnockedRecently)

	require.NoError(t, a.writeKnock(ctx, hostB.ID()))
	knocks := b.pollMailbox(ctx)
	require.Len(t, knocks, 1)
	id, err := knocks[0].verify(time.Now())
	require.NoError(t, err)
	require.Equal(t, hostA.ID(), id)

	require.Empty(t, b.pollMailbox(ctx), "a knock already read is not returned again")
}
