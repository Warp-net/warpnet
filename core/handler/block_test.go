//nolint:all
package handler

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubBlockUserResolver struct {
	getFn func(userId string) (domain.User, error)
}

func (s stubBlockUserResolver) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return domain.User{Id: userId, NodeId: "node-" + userId}, nil
}

type stubPeerBlocklister struct {
	blocklistFn func(peerId string) error
	captured    []string
	removed     []string
}

func (s *stubPeerBlocklister) BlocklistPermanent(peerId string) error {
	s.captured = append(s.captured, peerId)
	if s.blocklistFn != nil {
		return s.blocklistFn(peerId)
	}
	return nil
}

func (s *stubPeerBlocklister) BlocklistRemove(peerId string) error {
	s.removed = append(s.removed, peerId)
	return nil
}

type stubBlocksRepo struct {
	blockFn   func(blockerId, blockeeId string) error
	unblockFn func(blockerId, blockeeId string) error
	listFn    func(blockerId string, limit *uint64, cursor *string) ([]string, string, error)
}

func (s stubBlocksRepo) Block(b, e string) error {
	if s.blockFn != nil {
		return s.blockFn(b, e)
	}
	return nil
}

func (s stubBlocksRepo) Unblock(b, e string) error {
	if s.unblockFn != nil {
		return s.unblockFn(b, e)
	}
	return nil
}

func (s stubBlocksRepo) List(b string, l *uint64, c *string) ([]string, string, error) {
	if s.listFn != nil {
		return s.listFn(b, l, c)
	}
	return nil, "end", nil
}

type stubMutesRepo struct {
	muteFn   func(userId string) error
	unmuteFn func(userId string) error
	listFn   func(limit *uint64, cursor *string) ([]string, string, error)
}

func (s stubMutesRepo) Mute(id string) error {
	if s.muteFn != nil {
		return s.muteFn(id)
	}
	return nil
}

func (s stubMutesRepo) Unmute(id string) error {
	if s.unmuteFn != nil {
		return s.unmuteFn(id)
	}
	return nil
}

func (s stubMutesRepo) List(l *uint64, c *string) ([]string, string, error) {
	if s.listFn != nil {
		return s.listFn(l, c)
	}
	return nil, "end", nil
}

func TestStreamBlockHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamBlockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("empty blocker", func(t *testing.T) {
		_, err := StreamBlockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})(marshal(t, event.BlockEvent{BlockeeId: "b"}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("empty blockee", func(t *testing.T) {
		_, err := StreamBlockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})(marshal(t, event.BlockEvent{BlockerId: "a"}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("self block", func(t *testing.T) {
		_, err := StreamBlockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})(marshal(t, event.BlockEvent{BlockerId: "a", BlockeeId: "a"}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("repo error", func(t *testing.T) {
		repoErr := errors.New("boom")
		_, err := StreamBlockHandler(stubBlocksRepo{blockFn: func(_, _ string) error { return repoErr }}, stubBlockUserResolver{}, &stubPeerBlocklister{})(marshal(t, event.BlockEvent{BlockerId: "a", BlockeeId: "b"}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})
	t.Run("happy path escalates to peer blocklist", func(t *testing.T) {
		var gotBlocker, gotBlockee string
		userResolver := stubBlockUserResolver{getFn: func(uid string) (domain.User, error) {
			return domain.User{Id: uid, NodeId: "node-b"}, nil
		}}
		peerBl := &stubPeerBlocklister{}
		resp, err := StreamBlockHandler(stubBlocksRepo{blockFn: func(blocker, blockee string) error {
			gotBlocker = blocker
			gotBlockee = blockee
			return nil
		}}, userResolver, peerBl)(marshal(t, event.BlockEvent{BlockerId: "a", BlockeeId: "b"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		if resp != event.Accepted {
			t.Fatal("expected Accepted")
		}
		if gotBlocker != "a" || gotBlockee != "b" {
			t.Fatalf("bad repo args: %s/%s", gotBlocker, gotBlockee)
		}
		if len(peerBl.captured) != 1 || peerBl.captured[0] != "node-b" {
			t.Fatalf("expected peer block for node-b, got %v", peerBl.captured)
		}
	})
}

func TestStreamUnblockHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamUnblockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("empty blocker", func(t *testing.T) {
		_, err := StreamUnblockHandler(stubBlocksRepo{}, stubBlockUserResolver{}, &stubPeerBlocklister{})(marshal(t, event.BlockEvent{BlockeeId: "b"}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("happy path removes peer blocklist", func(t *testing.T) {
		peerBl := &stubPeerBlocklister{}
		resp, err := StreamUnblockHandler(
			stubBlocksRepo{},
			stubBlockUserResolver{getFn: func(uid string) (domain.User, error) {
				return domain.User{Id: uid, NodeId: "node-b"}, nil
			}},
			peerBl,
		)(marshal(t, event.UnblockEvent{BlockerId: "a", BlockeeId: "b"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		if resp != event.Accepted {
			t.Fatal("expected Accepted")
		}
		if len(peerBl.removed) != 1 || peerBl.removed[0] != "node-b" {
			t.Fatalf("expected peer unblock for node-b, got %v", peerBl.removed)
		}
	})
}

func TestStreamGetBlocksHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamGetBlocksHandler(stubBlocksRepo{})([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("empty user id", func(t *testing.T) {
		_, err := StreamGetBlocksHandler(stubBlocksRepo{})(marshal(t, event.GetBlocksEvent{}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("happy path", func(t *testing.T) {
		resp, err := StreamGetBlocksHandler(stubBlocksRepo{listFn: func(_ string, _ *uint64, _ *string) ([]string, string, error) {
			return []string{"x", "y"}, "end", nil
		}})(marshal(t, event.GetBlocksEvent{UserId: "a"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		r := resp.(event.GetBlocksResponse)
		if len(r.Ids) != 2 {
			t.Fatalf("expected 2 ids, got %d", len(r.Ids))
		}
		if r.Cursor != "end" {
			t.Fatalf("expected end cursor, got %s", r.Cursor)
		}
	})
}

func TestStreamMuteHandler(t *testing.T) {
	t.Run("empty mutee", func(t *testing.T) {
		_, err := StreamMuteHandler(stubMutesRepo{}, stubAuth{owner: domain.Owner{UserId: "a"}})(marshal(t, event.MuteEvent{}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("self mute", func(t *testing.T) {
		_, err := StreamMuteHandler(stubMutesRepo{}, stubAuth{owner: domain.Owner{UserId: "a"}})(marshal(t, event.MuteEvent{MuteeId: "a"}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("happy path", func(t *testing.T) {
		resp, err := StreamMuteHandler(stubMutesRepo{}, stubAuth{owner: domain.Owner{UserId: "a"}})(marshal(t, event.MuteEvent{MuteeId: "b"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		if resp != event.Accepted {
			t.Fatal("expected Accepted")
		}
	})
}

func TestStreamUnmuteHandler(t *testing.T) {
	t.Run("empty mutee", func(t *testing.T) {
		_, err := StreamUnmuteHandler(stubMutesRepo{})(marshal(t, event.MuteEvent{}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("happy path", func(t *testing.T) {
		resp, err := StreamUnmuteHandler(stubMutesRepo{})(marshal(t, event.UnmuteEvent{MuteeId: "b"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		if resp != event.Accepted {
			t.Fatal("expected Accepted")
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	bt, err := json.Marshal(v)
	require.NoError(t, err)
	return bt
}

func TestStreamGetMutesHandler(t *testing.T) {
	t.Run("malformed payload is rejected", func(t *testing.T) {
		_, err := StreamGetMutesHandler(stubMutesRepo{})([]byte("{"), nil)
		assert.Error(t, err)
	})

	t.Run("storage failure surfaces", func(t *testing.T) {
		repo := stubMutesRepo{listFn: func(*uint64, *string) ([]string, string, error) {
			return nil, "", errors.New("db down")
		}}
		_, err := StreamGetMutesHandler(repo)(mustJSON(t, event.GetMutesEvent{}), nil)
		assert.Error(t, err)
	})

	t.Run("ids and cursor are passed through", func(t *testing.T) {
		var gotLimit *uint64
		var gotCursor *string
		repo := stubMutesRepo{listFn: func(l *uint64, c *string) ([]string, string, error) {
			gotLimit, gotCursor = l, c
			return []string{"muted-a", "muted-b"}, "next-page", nil
		}}

		limit := uint64(2)
		cursor := "page-1"
		out, err := StreamGetMutesHandler(repo)(mustJSON(t, event.GetMutesEvent{
			Limit: &limit, Cursor: &cursor,
		}), nil)
		require.NoError(t, err)

		resp, ok := out.(event.GetMutesResponse)
		require.True(t, ok)
		assert.Equal(t, []domain.ID{"muted-a", "muted-b"}, resp.Ids)
		assert.Equal(t, "next-page", resp.Cursor)
		require.NotNil(t, gotLimit)
		assert.Equal(t, uint64(2), *gotLimit)
		require.NotNil(t, gotCursor)
		assert.Equal(t, "page-1", *gotCursor)
	})

	t.Run("empty mute list is an empty slice not nil", func(t *testing.T) {
		repo := stubMutesRepo{listFn: func(*uint64, *string) ([]string, string, error) {
			return nil, "", nil
		}}
		out, err := StreamGetMutesHandler(repo)(mustJSON(t, event.GetMutesEvent{}), nil)
		require.NoError(t, err)

		resp := out.(event.GetMutesResponse)
		assert.NotNil(t, resp.Ids, "clients decode an absent array as a parse failure")
		assert.Empty(t, resp.Ids)
	})
}

func TestEscalateToPeerBlocklist(t *testing.T) {
	t.Run("nil dependencies are a no-op", func(t *testing.T) {
		assert.NotPanics(t, func() { escalateToPeerBlocklist(nil, &stubPeerBlocklister{}, "u") })
		assert.NotPanics(t, func() { escalateToPeerBlocklist(stubBlockUserResolver{}, nil, "u") })
	})

	t.Run("blocks the target's node", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		escalateToPeerBlocklist(stubBlockUserResolver{}, peers, "victim")
		assert.Equal(t, []string{"node-victim"}, peers.captured)
	})

	t.Run("unknown user is skipped quietly", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		escalateToPeerBlocklist(users, peers, "ghost")
		assert.Empty(t, peers.captured)
	})

	t.Run("lookup failure is swallowed", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("db down")
		}}
		escalateToPeerBlocklist(users, peers, "victim")
		assert.Empty(t, peers.captured)
	})

	t.Run("user without a node id is skipped", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: ""}, nil
		}}
		escalateToPeerBlocklist(users, peers, "bridged")
		assert.Empty(t, peers.captured)
	})

	t.Run("blocklist failure does not propagate", func(t *testing.T) {
		peers := &stubPeerBlocklister{blocklistFn: func(string) error { return errors.New("nope") }}
		assert.NotPanics(t, func() {
			escalateToPeerBlocklist(stubBlockUserResolver{}, peers, "victim")
		})
	})
}

func TestRemovePeerBlocklist(t *testing.T) {
	t.Run("nil dependencies are a no-op", func(t *testing.T) {
		assert.NotPanics(t, func() { removePeerBlocklist(nil, &stubPeerBlocklister{}, "u") })
		assert.NotPanics(t, func() { removePeerBlocklist(stubBlockUserResolver{}, nil, "u") })
	})

	t.Run("unblocks the target's node", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		removePeerBlocklist(stubBlockUserResolver{}, peers, "victim")
		assert.Equal(t, []string{"node-victim"}, peers.removed)
	})

	t.Run("unknown user is skipped", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(string) (domain.User, error) {
			return domain.User{}, database.ErrUserNotFound
		}}
		removePeerBlocklist(users, peers, "ghost")
		assert.Empty(t, peers.removed)
	})

	t.Run("lookup failure is swallowed", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(string) (domain.User, error) {
			return domain.User{}, errors.New("db down")
		}}
		removePeerBlocklist(users, peers, "victim")
		assert.Empty(t, peers.removed)
	})

	t.Run("user without a node id is skipped", func(t *testing.T) {
		peers := &stubPeerBlocklister{}
		users := stubBlockUserResolver{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id}, nil
		}}
		removePeerBlocklist(users, peers, "bridged")
		assert.Empty(t, peers.removed)
	})
}

func TestBlockingABridgedUserLeavesTheGatewayConnected(t *testing.T) {
	users := stubBlockUserResolver{getFn: func(id string) (domain.User, error) {
		return domain.User{Id: id, NodeId: bridge.GatewayNodeID(), Network: bridge.MastodonNetwork}, nil
	}}
	peerBl := &stubPeerBlocklister{}

	_, err := StreamBlockHandler(stubBlocksRepo{}, users, peerBl)(
		marshal(t, event.BlockEvent{BlockerId: "a", BlockeeId: "ap:alice@mastodon.social"}), nil)
	require.NoError(t, err)
	assert.Empty(t, peerBl.captured, "the gateway serves every bridged user")

	_, err = StreamUnblockHandler(stubBlocksRepo{}, users, peerBl)(
		marshal(t, event.UnblockEvent{BlockerId: "a", BlockeeId: "ap:alice@mastodon.social"}), nil)
	require.NoError(t, err)
	assert.Empty(t, peerBl.removed)
}

func TestPeerBlocklistFollowsTheNodeIdChanges(t *testing.T) {
	moved := domain.User{Id: "victim", NodeId: "node-3", NodeIdChanges: []domain.NodeIdChange{
		{From: "node-1", To: "node-2"}, {From: "node-2", To: "node-3"},
	}}
	users := stubBlockUserResolver{getFn: func(string) (domain.User, error) { return moved, nil }}

	peers := &stubPeerBlocklister{}
	escalateToPeerBlocklist(users, peers, "victim")
	assert.Equal(t, []string{"node-1", "node-2", "node-3"}, peers.captured, "a new login can't escape a block")

	removePeerBlocklist(users, peers, "victim")
	assert.Equal(t, []string{"node-1", "node-2", "node-3"}, peers.removed)
}
