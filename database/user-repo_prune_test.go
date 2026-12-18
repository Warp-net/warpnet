//nolint:all
package database

import (
	"fmt"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func TestRTTRangeSortsNumerically(t *testing.T) {
	repo := newWhoToFollowRepo(t)
	createAll(t, repo,
		domain.User{Id: "slow@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork, RoundTripTime: 125000},
		domain.User{Id: "mid@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork, RoundTripTime: 45000},
		domain.User{Id: "fast@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork, RoundTripTime: 7},
	)
	limit := uint64(10)
	users, _, err := repo.List(&limit, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"fast@mastodon.social", "mid@mastodon.social", "slow@mastodon.social"}, idsOfUsers(users))
}

func TestCreateWithTTL(t *testing.T) {
	t.Run("a short-lived user does not claim its node", func(t *testing.T) {
		repo := newWhoToFollowRepo(t)
		createAll(t, repo, domain.User{Id: bridge.EntryHandle, NodeId: "gw", Network: bridge.MastodonNetwork})
		_, err := repo.CreateWithTTL(domain.User{Id: "a@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork}, time.Hour)
		require.NoError(t, err)

		got, err := repo.GetByNodeID("gw")
		require.NoError(t, err)
		require.Equal(t, bridge.EntryHandle, got.Id)
		_, err = repo.Get("a@mastodon.social")
		require.NoError(t, err)
	})

	t.Run("a short-lived user expires", func(t *testing.T) {
		repo := newWhoToFollowRepo(t)
		_, err := repo.CreateWithTTL(domain.User{Id: "a@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork}, time.Second)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			_, err := repo.Get("a@mastodon.social")
			return err != nil
		}, 5*time.Second, 100*time.Millisecond)
		limit := uint64(10)
		users, _, err := repo.List(&limit, nil)
		require.NoError(t, err)
		require.Empty(t, users)
	})
}

func TestPruneNodeUsers(t *testing.T) {
	keepOnly := func(ids ...string) func(string) bool {
		return func(id string) bool {
			for _, k := range ids {
				if k == id {
					return true
				}
			}
			return false
		}
	}

	t.Run("drops the node's users except the kept ones", func(t *testing.T) {
		repo := newWhoToFollowRepo(t)
		createAll(t, repo,
			domain.User{Id: bridge.EntryHandle, NodeId: "gw", Network: bridge.MastodonNetwork},
			domain.User{Id: "a@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork},
			domain.User{Id: "b@threads.net", NodeId: "gw", Network: bridge.ThreadsNetwork},
			domain.User{Id: "npub1c@nostr.com", NodeId: "gw", Network: bridge.NostrNetwork},
			domain.User{Id: "native", NodeId: "warp-node"},
			domain.User{Id: "followed@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork},
		)
		putStoredUnderNone(t, repo, domain.User{Id: "legacy@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork})

		deleted, err := repo.PruneNodeUsers("gw", keepOnly(bridge.EntryHandle, "followed@mastodon.social"))
		require.NoError(t, err)
		require.Equal(t, 4, deleted)

		for _, id := range []string{"a@mastodon.social", "b@threads.net", "npub1c@nostr.com", "legacy@mastodon.social"} {
			_, err := repo.Get(id)
			require.ErrorIs(t, err, ErrUserNotFound, id)
		}
		limit := uint64(100)
		users, _, err := repo.List(&limit, nil)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{bridge.EntryHandle, "followed@mastodon.social", "native"}, idsOfUsers(users))

		got, err := repo.GetByNodeID("gw")
		require.NoError(t, err, "the node index pointed at a kept user and must stay")
		require.Equal(t, "followed@mastodon.social", got.Id)
		got, err = repo.GetByNodeID("warp-node")
		require.NoError(t, err)
		require.Equal(t, "native", got.Id)
	})

	t.Run("a node index pointing at a pruned user goes with it", func(t *testing.T) {
		repo := newWhoToFollowRepo(t)
		createAll(t, repo,
			domain.User{Id: bridge.EntryHandle, NodeId: "gw", Network: bridge.MastodonNetwork},
			domain.User{Id: "a@mastodon.social", NodeId: "gw", Network: bridge.MastodonNetwork},
		)
		deleted, err := repo.PruneNodeUsers("gw", keepOnly(bridge.EntryHandle))
		require.NoError(t, err)
		require.Equal(t, 1, deleted)

		_, err = repo.GetByNodeID("gw")
		require.ErrorIs(t, err, ErrUserNotFound, "no dangling node index")
		_, err = repo.Get(bridge.EntryHandle)
		require.NoError(t, err)
	})

	t.Run("pages through more users than one scan page", func(t *testing.T) {
		repo := newWhoToFollowRepo(t)
		n := int(pruneScanPage)*2 + 7
		for i := range n {
			_, err := repo.Create(domain.User{Id: fmt.Sprintf("u%d@mastodon.social", i), NodeId: "gw", Network: bridge.MastodonNetwork})
			require.NoError(t, err)
		}
		deleted, err := repo.PruneNodeUsers("gw", keepOnly())
		require.NoError(t, err)
		require.Equal(t, n, deleted)
		limit := uint64(10)
		users, _, err := repo.List(&limit, nil)
		require.NoError(t, err)
		require.Empty(t, users)
	})

	t.Run("an empty node id is refused", func(t *testing.T) {
		_, err := newWhoToFollowRepo(t).PruneNodeUsers("", keepOnly())
		require.Error(t, err)
	})
}
