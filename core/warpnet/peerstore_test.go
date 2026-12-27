// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

//nolint:all
package warpnet_test

import (
	"context"
	"testing"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/stretchr/testify/require"
)

func newNodeRepo(t *testing.T) *database.NodeRepo {
	t.Helper()
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	t.Cleanup(db.Close)
	return database.NewNodeRepo(db)
}

func TestPeerstoreSeesNoProtocolsOfBlocklistedPeer(t *testing.T) {
	const dhtProtocol = "/testnet/kad/1.0.0"
	repo := newNodeRepo(t)
	peerId := warpnet.FromStringToPeerID("12D3KooWJWoaqZhDaoEFshF7Rh1bpY9ohihFhzcW6d69Lr2NASuq")

	store, err := warpnet.NewPeerstore(context.Background(), repo)
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, store.SetProtocols(peerId, dhtProtocol))

	require.NoError(t, repo.BlocklistPermanent(peerId.String()))
	supported, err := store.FirstSupportedProtocol(peerId, dhtProtocol)
	require.NoError(t, err)
	require.Empty(t, supported, "the DHT takes in only peers that speak its protocol")

	require.NoError(t, repo.BlocklistRemove(peerId.String()))
	supported, err = store.FirstSupportedProtocol(peerId, dhtProtocol)
	require.NoError(t, err)
	require.Equal(t, warpnet.WarpProtocolID(dhtProtocol), supported)
}
