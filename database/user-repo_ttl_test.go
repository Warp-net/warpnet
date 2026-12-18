//nolint:all
package database

import (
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
