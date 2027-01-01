//nolint:all
package handler

import (
	"errors"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

func TestStreamGetUserHandlerBranches(t *testing.T) {
	const owner = "owner-1"
	auth := stubAuth{owner: domain.Owner{UserId: owner, NodeId: "own-node"}}

	t.Run("own profile tolerates failing counters", func(t *testing.T) {
		counterErr := errors.New("counter down")
		follows := stubUserFollowsCounter{
			getFollowersCountFn:  func(string) (uint64, error) { return 0, counterErr },
			getFollowingsCountFn: func(string) (uint64, error) { return 0, counterErr },
		}
		tweets := stubUserTweetsCounter{tweetsCountFn: func(string) (uint64, error) {
			return 0, counterErr
		}}

		out, err := StreamGetUserHandler(tweets, follows, stubUserFetcher{}, auth, stubUserStreamer{})(
			marshal(t, event.GetUserEvent{UserId: owner}), nil)
		require.NoError(t, err)
		require.Equal(t, owner, out.(domain.User).Id)
	})

	t.Run("unknown user is fetched from its node and cached", func(t *testing.T) {
		var created domain.User
		repo := stubUserFetcher{
			getFn: func(string) (domain.User, error) {
				return domain.User{}, database.ErrUserNotFound
			},
			createFn: func(u domain.User) (domain.User, error) {
				created = u
				return u, nil
			},
		}
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: "other-1", Username: "remote-name"})
		}}

		out, err := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, repo, auth, streamer)(
			marshal(t, event.GetUserEvent{UserId: "other-1", NodeId: "other-node"}), nil)
		require.NoError(t, err)
		require.Equal(t, "remote-name", out.(domain.User).Username)
		require.Equal(t, "remote-name", created.Username)
	})

	t.Run("unknown and unreachable user is an error", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("offline")
		}}

		_, err := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, repo, auth, streamer)(
			marshal(t, event.GetUserEvent{UserId: "other-1", NodeId: "other-node"}), nil)
		require.Error(t, err)
	})

	t.Run("unknown bridged user without a node hint is asked of the gateway", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		var asked string
		streamer := stubUserStreamer{genericStreamFn: func(nodeId string, _ stream.WarpRoute, _ any) ([]byte, error) {
			asked = nodeId
			return json.Marshal(domain.User{Id: "npub1abc@nostr.com", Username: "ed", NodeId: bridge.GatewayNodeID()})
		}}

		out, err := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, repo, auth, streamer)(
			marshal(t, event.GetUserEvent{UserId: "npub1abc@nostr.com"}), nil)
		require.NoError(t, err)
		require.Equal(t, bridge.GatewayNodeID(), asked)
		require.Equal(t, "ed", out.(domain.User).Username)
	})

	t.Run("user hosted on this node is returned as-is", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "own-node"}, nil
		}}
		out, err := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, repo, auth, stubUserStreamer{})(
			marshal(t, event.GetUserEvent{UserId: "other-1"}), nil)
		require.NoError(t, err)
		require.Equal(t, "own-node", out.(domain.User).NodeId)
	})
}

func TestUpdateOtherUser(t *testing.T) {
	base := domain.User{Id: "other-1", NodeId: "other-node", Username: "known"}
	ev := event.GetUserEvent{UserId: base.Id}

	t.Run("offline node is an error and leaves the status to the status route", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, warpnet.ErrNodeIsOffline
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
		require.False(t, got.IsOffline)
	})

	t.Run("stream failure returns the user untouched", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("boom")
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.Error(t, err)
		require.False(t, got.IsOffline)
		require.Equal(t, "known", got.Username)
	})

	t.Run("user-not-found response is an error and leaves the status alone", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.ResponseError{Message: "user not found"})
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.Error(t, err)
		require.False(t, got.IsOffline)
	})

	t.Run("other error responses leave the user alone", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.ResponseError{Message: "internal"})
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.Error(t, err)
		require.False(t, got.IsOffline)
	})

	t.Run("garbage response leaves the user alone but stamps last-seen", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.NoError(t, err)
		require.NotNil(t, got.LastSeen)
		require.False(t, got.IsOffline)
	})

	t.Run("valid response merges and stamps last-seen", func(t *testing.T) {
		streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: base.Id, Username: "fresh"})
		}}
		got, err := updateOtherUser(ev, base, streamer)
		require.NoError(t, err)
		require.Equal(t, "fresh", got.Username)
		require.NotNil(t, got.LastSeen)
		require.False(t, got.IsOffline)
	})
}

func TestRefreshUsers(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}
	ev := event.GetAllUsersEvent{UserId: "other-user"}

	t.Run("owner refreshes fediverse users from the gateway", func(t *testing.T) {
		var expiring []string
		repo := stubUserFetcher{
			createFn: func(u domain.User) (domain.User, error) {
				t.Fatalf("a gateway suggestion was stored for good: %s", u.Id)
				return u, nil
			},
			updateFn: func(userId string, u domain.User) (domain.User, error) {
				t.Fatalf("a gateway suggestion was updated, which drops its expiry: %s", userId)
				return u, nil
			},
			createWithTTLFn: func(u domain.User, ttl time.Duration) (domain.User, error) {
				require.Equal(t, bridgedUserTTL, ttl)
				expiring = append(expiring, u.Id)
				return u, nil
			},
		}
		ownerEv := event.GetAllUsersEvent{UserId: selfInfo.OwnerId}
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			require.Equal(t, bridge.GatewayNodeID(), nodeId)
			require.Equal(t, stream.WarpRoute(event.PUBLIC_GET_WHOTOFOLLOW), path)
			require.Equal(t, ownerEv, data)
			return json.Marshal(event.UsersResponse{Users: []domain.User{
				{Id: "alice@mastodon.social", NodeId: bridge.GatewayNodeID(), Network: bridge.MastodonNetwork},
			}})
		}}
		refreshUsers(repo, ownerEv, streamer)
		require.Equal(t, []string{"alice@mastodon.social"}, expiring)
	})

	t.Run("a bridged account's users are not asked of the gateway", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: bridge.GatewayNodeID(), Network: bridge.MastodonNetwork}, nil
		}}
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			t.Fatal("the gateway was asked for users on behalf of a bridged account")
			return nil, nil
		}}
		refreshUsers(repo, event.GetAllUsersEvent{UserId: bridge.EntryHandle}, streamer)
	})

	t.Run("unknown user is skipped", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		refreshUsers(repo, ev, stubUserStreamer{nodeInfo: selfInfo})
	})

	t.Run("lookup failure is skipped", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("down")
		}}
		refreshUsers(repo, ev, stubUserStreamer{nodeInfo: selfInfo})
	})

	t.Run("own node is skipped", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		refreshUsers(repo, ev, stubUserStreamer{nodeInfo: selfInfo})
	})

	otherNodeRepo := func(create func(domain.User) (domain.User, error)) stubUserFetcher {
		return stubUserFetcher{
			getFn: func(id string) (domain.User, error) {
				return domain.User{Id: id, NodeId: "other-node"}, nil
			},
			createFn: create,
		}
	}

	t.Run("stream failure is skipped", func(t *testing.T) {
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, errors.New("offline")
		}}
		refreshUsers(otherNodeRepo(nil), ev, streamer)
	})

	t.Run("error response is skipped", func(t *testing.T) {
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.ResponseError{Message: "boom"})
		}}
		refreshUsers(otherNodeRepo(nil), ev, streamer)
	})

	t.Run("garbage response is skipped", func(t *testing.T) {
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		refreshUsers(otherNodeRepo(nil), ev, streamer)
	})

	t.Run("stores only foreign online users", func(t *testing.T) {
		var stored []string
		repo := otherNodeRepo(func(u domain.User) (domain.User, error) {
			stored = append(stored, u.Id)
			return u, nil
		})
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.UsersResponse{Users: []domain.User{
				{Id: "keep-me", NodeId: "far-node"},
				{Id: "offline-one", NodeId: "far-node", IsOffline: true},
				{Id: "loops-back", NodeId: nodeId.String()},
				{Id: selfInfo.OwnerId, NodeId: "far-node"},
			}})
		}}
		refreshUsers(repo, ev, streamer)
		require.Equal(t, []string{"keep-me"}, stored)
	})

	t.Run("bridged users relayed by another node expire", func(t *testing.T) {
		var stored, expiring []string
		repo := otherNodeRepo(func(u domain.User) (domain.User, error) {
			stored = append(stored, u.Id)
			return u, nil
		})
		repo.createWithTTLFn = func(u domain.User, ttl time.Duration) (domain.User, error) {
			require.Equal(t, bridgedUserTTL, ttl)
			expiring = append(expiring, u.Id)
			return u, nil
		}
		streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(event.UsersResponse{Users: []domain.User{
				{Id: "native", NodeId: "far-node"},
				{Id: "bob@mastodon.social", NodeId: bridge.GatewayNodeID(), Network: bridge.MastodonNetwork},
				{Id: "npub1x@nostr.com", NodeId: "other-gateway", Network: bridge.NostrNetwork},
			}})
		}}
		refreshUsers(repo, ev, streamer)
		require.Equal(t, []string{"native"}, stored)
		require.Equal(t, []string{"bob@mastodon.social", "npub1x@nostr.com"}, expiring)
	})
}

func TestStreamGetUsersHandlerRefreshesWhenEmpty(t *testing.T) {
	nodeId, _ := nodeIdentity(t)
	selfInfo := warpnet.NodeInfo{ID: nodeId, OwnerId: "owner-1"}

	calls := 0
	repo := stubUserFetcher{
		listFn: func(*uint64, *string) ([]domain.User, string, error) {
			calls++
			if calls == 1 {
				return nil, "", nil
			}
			return []domain.User{{Id: "u1"}}, "cursor-1", nil
		},
		getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "other-node"}, nil
		},
	}
	streamer := stubUserStreamer{nodeInfo: selfInfo, genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		return json.Marshal(event.UsersResponse{Users: []domain.User{{Id: "u1", NodeId: "far-node"}}})
	}}

	out, err := StreamGetUsersHandler(repo, streamer)(
		marshal(t, event.GetAllUsersEvent{UserId: "other-user"}), nil)
	require.NoError(t, err)
	require.Len(t, out.(event.UsersResponse).Users, 1)
	require.Equal(t, "cursor-1", out.(event.UsersResponse).Cursor)
}
