// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

//nolint:all
package warpnet_test

import (
	"context"
	"encoding/base32"
	"testing"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/datastore"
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

func peerAddrsKey(peerId warpnet.WarpPeerID) datastore.Key {
	return datastore.NewKey("/peers/addrs/" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(peerId)))
}

func providerKey(peerId warpnet.WarpPeerID) datastore.Key {
	return datastore.NewKey("/providers/CIQA/" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(peerId)))
}

func TestBlocklistedPeerKeysAreHidden(t *testing.T) {
	ctx := context.Background()
	repo := newNodeRepo(t)
	store := warpnet.HideBlocklistedPeers(repo)
	blocked := warpnet.FromStringToPeerID("12D3KooWD3eckifWpRn9wQpMG9R9hX3sD158z7EqHWmweQAJU5SA")
	allowed := warpnet.FromStringToPeerID("12D3KooWH5YPwJiptN44YWhwePX1jHrnCLfXzEqQTMnto6fgKcHz")
	require.NoError(t, store.Put(ctx, peerAddrsKey(blocked), []byte("addrs")))
	require.NoError(t, store.Put(ctx, peerAddrsKey(allowed), []byte("addrs")))
	require.NoError(t, store.Put(ctx, providerKey(blocked), []byte("provider")))
	require.NoError(t, repo.BlocklistPermanent(blocked.String()))

	_, err := store.Get(ctx, peerAddrsKey(blocked))
	require.ErrorIs(t, err, datastore.ErrNotFound)
	_, err = store.Get(ctx, providerKey(blocked))
	require.ErrorIs(t, err, datastore.ErrNotFound, "a blocklisted peer's provider records are hidden too")
	has, err := store.Has(ctx, peerAddrsKey(blocked))
	require.NoError(t, err)
	require.False(t, has)
	_, err = store.GetSize(ctx, peerAddrsKey(blocked))
	require.ErrorIs(t, err, datastore.ErrNotFound)

	results, err := store.Query(ctx, datastore.Query{Prefix: "/peers/addrs"})
	require.NoError(t, err)
	entries, err := results.Rest()
	require.NoError(t, err)
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	require.Contains(t, keys, peerAddrsKey(allowed).String())
	require.NotContains(t, keys, peerAddrsKey(blocked).String())

	_, err = repo.Get(ctx, peerAddrsKey(blocked))
	require.NoError(t, err, "the repo itself still keeps the record")

	require.NoError(t, repo.BlocklistRemove(blocked.String()))
	value, err := store.Get(ctx, peerAddrsKey(blocked))
	require.NoError(t, err, "an unblocked peer's keys are back")
	require.Equal(t, []byte("addrs"), value)
}

func TestPeerstoreSeesNoProtocolsOfBlocklistedPeer(t *testing.T) {
	const dhtProtocol = "/testnet/kad/1.0.0"
	repo := newNodeRepo(t)
	peerId := warpnet.FromStringToPeerID("12D3KooWJWoaqZhDaoEFshF7Rh1bpY9ohihFhzcW6d69Lr2NASuq")

	store, err := warpnet.NewPeerstore(context.Background(), warpnet.HideBlocklistedPeers(repo))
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
