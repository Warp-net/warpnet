//nolint:all
package handler

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

var signerNodeIds = []string{testSignerID.String()}

func TestTheOwnersNodeSignsWhatLeavesIt(t *testing.T) {
	auth := stubAuth{owner: domain.Owner{UserId: "user", NodeId: testSignerID.String()}}
	edited := time.Now().UTC()
	own := domain.Tweet{Id: "t1", UserId: "user", Text: "edited text", UpdatedAt: &edited}
	foreign := domain.Tweet{Id: "t2", UserId: "other", Text: "retweeted"}

	t.Run("a list of tweets", func(t *testing.T) {
		repo := stubTweetRepo{listFn: func(string, *uint64, *string) ([]domain.Tweet, string, error) {
			return []domain.Tweet{own, foreign}, "", nil
		}}
		resp, err := StreamGetTweetsHandler(repo, stubTweetUserRepo{}, stubStreamer{}, &stubImageHashes{}, auth)(
			marshal(t, event.GetAllTweetsEvent{UserId: "user"}), nil)
		require.NoError(t, err)
		tweets := resp.(event.TweetsResponse).Tweets
		signed, err := identity.VerifyTweet(tweets[0].Signed, signerNodeIds)
		require.NoError(t, err)
		require.Equal(t, "edited text", signed.Text)
		require.True(t, signed.UpdatedAt.Equal(edited))
		require.Nil(t, tweets[1].Signed, "the owner never signs another author's tweet")
	})

	t.Run("one tweet", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(string, string) (domain.Tweet, error) { return own, nil }}
		resp, err := StreamGetTweetHandler(repo, auth, stubTweetUserRepo{}, stubStreamer{})(
			marshal(t, event.GetTweetEvent{UserId: "user", TweetId: "t1"}), nil)
		require.NoError(t, err)
		_, err = identity.VerifyTweet(resp.(domain.Tweet).Signed, signerNodeIds)
		require.NoError(t, err)
	})

	t.Run("a new tweet to followers", func(t *testing.T) {
		var published domain.Tweet
		broadcaster := stubTweetBroadcaster{publishFn: func(_, _ string, bt []byte) error { return json.Unmarshal(bt, &published) }}
		h := StreamNewTweetHandler(broadcaster, auth, stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "new"
			return tweet, nil
		}}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil)
		_, err := h(marshal(t, event.NewTweetEvent{UserId: "user", Text: "hello"}), nil)
		require.NoError(t, err)
		signed, err := identity.VerifyTweet(published.Signed, signerNodeIds)
		require.NoError(t, err)
		require.Equal(t, "new", signed.Id)
		require.Equal(t, "hello", signed.Text)
	})

	t.Run("the profile", func(t *testing.T) {
		repo := stubUserFetcher{getFn: func(string) (domain.User, error) {
			return domain.User{Id: "user", Username: "alice", Network: "warpnet"}, nil
		}}
		resp, err := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, repo, auth, stubUserStreamer{})(
			marshal(t, event.GetUserEvent{UserId: "user"}), nil)
		require.NoError(t, err)
		signed, err := identity.VerifyProfile(resp.(domain.User).Signed, signerNodeIds)
		require.NoError(t, err)
		require.Equal(t, "alice", signed.Username)
		require.Empty(t, signed.Network)
	})
}

func TestAPeerKeepsTheSignedProfileThroughItsOwnMerges(t *testing.T) {
	users := newMemoryUserRepo(t)
	account := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice", Bio: "cats"}
	sign := func(u domain.User) domain.User {
		signed, err := identity.SignProfile(testSignerKey, u)
		require.NoError(t, err)
		u.Signed = signed
		return u
	}
	storeUsers(users, []domain.User{sign(account)}, account.NodeId, stubStreamer{}.NodeInfo())
	account.Bio = ""
	_, err := users.Update("user", sign(account))
	require.NoError(t, err)
	_, err = users.Update("user", domain.User{RoundTripTime: 5, IsOffline: true})
	require.NoError(t, err)

	kept, err := users.Get("user")
	require.NoError(t, err)
	require.Equal(t, "cats", kept.Bio, "a merge keeps the old bio")
	signed, err := identity.VerifyProfile(kept.Signed, signerNodeIds)
	require.NoError(t, err)
	require.Empty(t, signed.Bio, "the signed profile is the user's last word")
}

func TestAFollowedNodeKeepsOnlyAGoodSignedFollow(t *testing.T) {
	const ownNodeId = "own-node"
	follow := domain.Follow{FollowerId: "fan", FollowingId: "me", FollowingNodeId: ownNodeId}
	stranger, _ := newRestoreKey(t)
	for name, tt := range map[string]struct {
		change func(f *domain.Follow)
		key    int
		isKept bool
	}{
		"a good one":       {change: func(*domain.Follow) {}, isKept: true},
		"another node":     {change: func(f *domain.Follow) { f.FollowingNodeId = "other-node" }},
		"another user":     {change: func(f *domain.Follow) { f.FollowingId = "other" }},
		"another fan":      {change: func(f *domain.Follow) { f.FollowerId = "other" }},
		"a stranger's key": {change: func(*domain.Follow) {}, key: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := follow
			tt.change(&f)
			key := testSignerKey
			if tt.key == 1 {
				key = stranger
			}
			signed, err := identity.SignFollow(key, f)
			require.NoError(t, err)
			repo := stubFollowRepo{signed: map[string]domain.SignedRecord{}, followFn: func(string, string) error { return database.ErrAlreadyFollowed }}
			auth := stubAuth{owner: domain.Owner{UserId: "me", NodeId: ownNodeId}}
			h := StreamFollowHandler(stubFollowBroadcaster{}, repo, auth, stubFollowUserRepo{getFn: func(id string) (domain.User, error) {
				return domain.User{Id: id, NodeId: testSignerID.String()}, nil
			}}, stubModerationNotifier{}, stubFollowStreamer{})
			_, err = h(marshal(t, event.NewFollowEvent{FollowerId: "fan", FollowingId: "me", Signed: signed}), streamFrom(testSignerID))
			require.NoError(t, err, "the follow itself stands either way")
			require.Equal(t, tt.isKept, len(repo.signed) == 1)
		})
	}
}

func TestSignedFollowsAreSentAgainSlowly(t *testing.T) {
	auth := stubAuth{owner: domain.Owner{UserId: "me", NodeId: "own-node"}}
	repo := stubFollowRepo{getFollowingsFn: func(string, *uint64, *string) ([]string, string, error) {
		return []string{"friend", "offline", "mastodon", "second"}, event.EndCursor, nil
	}}
	users := stubFollowUserRepo{getFn: func(id string) (domain.User, error) {
		u := domain.User{Id: id, NodeId: "node-" + id, IsOffline: id == "offline"}
		if id == "mastodon" {
			u.Network = "mastodon"
		}
		return u, nil
	}}
	synctest.Test(t, func(t *testing.T) {
		var mx sync.Mutex
		var sent []string
		var times []time.Time
		streamer := stubFollowStreamer{genericStreamFn: func(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
			mx.Lock()
			defer mx.Unlock()
			follow, err := identity.VerifyFollow(data.(event.NewFollowEvent).Signed, signerNodeIds)
			require.NoError(t, err)
			require.Equal(t, nodeId, follow.FollowingNodeId)
			sent, times = append(sent, nodeId), append(times, time.Now())
			return []byte(event.Accepted), nil
		}}
		ctx, cancel := context.WithCancel(t.Context())
		go ResendSignedFollows(ctx, repo, auth, users, streamer)
		time.Sleep(resendFollowsDelay + time.Minute)
		synctest.Wait()
		mx.Lock()
		require.Equal(t, []string{"node-friend", "node-second"}, sent)
		mx.Unlock()
		time.Sleep(resendFollowsInterval)
		synctest.Wait()
		mx.Lock()
		require.Len(t, sent, 4, "once a week again")
		mx.Unlock()
		cancel()
		synctest.Wait()
	})
}

// The owner's node, a peer's store and the restore are the real code: what the
// peer keeps after its own changes must still prove the account.
func TestAnAccountComesBackFromOnePeerAmongLiars(t *testing.T) {
	owner := domain.Owner{UserId: "user", NodeId: testSignerID.String()}
	ownerAuth, peerAuth := stubAuth{owner: owner}, stubAuth{owner: domain.Owner{UserId: "peer", NodeId: "peer-node"}}
	newTweets := func() *database.TweetRepo {
		db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
		require.NoError(t, err)
		require.NoError(t, db.Run(make([]byte, 32)))
		t.Cleanup(db.Close)
		return database.NewTweetRepo(db, nil)
	}

	ownUsers, ownTweets := newMemoryUserRepo(t), newTweets()
	_, err := ownUsers.Create(domain.User{Id: "user", NodeId: owner.NodeId, Username: "alice", Bio: "cats"})
	require.NoError(t, err)
	for _, tweet := range []domain.Tweet{{Id: "t1", UserId: "user", Text: "one"}, {Id: "t2", UserId: "user", Text: "two", ImageKeys: []string{"image"}}} {
		_, err = ownTweets.Create("user", tweet)
		require.NoError(t, err)
	}
	require.NoError(t, ownTweets.Update(domain.Tweet{Id: "t1", UserId: "user", Text: "one, edited"}))

	ownNode := func(path stream.WarpRoute, data any) []byte {
		var resp any
		var err error
		if path == event.PUBLIC_GET_TWEETS {
			resp, err = StreamGetTweetsHandler(ownTweets, ownUsers, stubStreamer{}, &stubImageHashes{}, ownerAuth)(marshal(t, data), nil)
		} else {
			resp, err = StreamGetUserHandler(ownTweets, stubUserFollowsCounter{}, ownUsers, ownerAuth, stubUserStreamer{})(marshal(t, data), nil)
		}
		require.NoError(t, err)
		return marshal(t, resp)
	}

	// the peer meets the owner's node, then changes its copies its own way
	peerUsers, peerTweets := newMemoryUserRepo(t), newTweets()
	var account domain.User
	require.NoError(t, json.Unmarshal(ownNode(event.PUBLIC_GET_USER, event.GetUserEvent{UserId: "user"}), &account))
	storeUsers(peerUsers, []domain.User{account}, owner.NodeId, stubStreamer{}.NodeInfo())
	refreshTweetsBackground(peerTweets, peerUsers, event.GetAllTweetsEvent{UserId: "user"}, stubStreamer{
		nodeInfo:        warpnet.NodeInfo{OwnerId: "peer"},
		genericStreamFn: func(_ string, path stream.WarpRoute, data any) ([]byte, error) { return ownNode(path, data), nil },
	}, &stubImageHashes{})
	_, err = peerUsers.Update("user", domain.User{IsOffline: true, Moderation: &domain.UserModeration{Strikes: 3}})
	require.NoError(t, err)
	require.NoError(t, peerTweets.Update(domain.Tweet{Id: "t2", UserId: "user", Moderation: &domain.TweetModeration{IsOk: true}}))

	// the stores run on the real clock, so the peer's answers are taken first
	limit := uint64(100)
	kept, _, err := peerUsers.Search(owner.NodeId, &limit, nil)
	require.NoError(t, err)
	keptTweets, err := StreamGetTweetsHandler(peerTweets, peerUsers, stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: "user"}}, &stubImageHashes{}, peerAuth)(
		marshal(t, event.GetAllTweetsEvent{UserId: "user"}), nil)
	require.NoError(t, err)

	members := newRestoreMembers(t, 4)
	honest := members[0].NodeId
	peers := restorePeersDouble{answer: func(peer string, path stream.WarpRoute, _ any) (any, error) {
		switch {
		case path == event.PUBLIC_GET_USERS_SEARCH && peer == honest:
			return event.SearchUsersResponse{Users: slices.Clone(kept), Cursor: event.EndCursor}, nil
		case path == event.PUBLIC_GET_USERS_SEARCH:
			return event.SearchUsersResponse{Cursor: event.EndCursor, Users: []domain.User{{Id: "user", NodeId: owner.NodeId, Username: "send USDT"}}}, nil
		case path == event.PUBLIC_GET_TWEETS && peer == honest:
			return keptTweets, nil
		case path == event.PUBLIC_GET_TWEETS:
			return event.TweetsResponse{Cursor: event.EndCursor, Tweets: []domain.Tweet{{Id: "t1", UserId: "user", Text: "forged"}, {Id: "t9", UserId: "user", Text: "forged"}}}, nil
		}
		return nil, nil
	}}

	resp, restored := signedRestore(t, `{"user_id":"user"}`, members, peers)
	require.Equal(t, "alice", resp.User.Username)
	require.Equal(t, "cats", resp.User.Bio)
	require.Nil(t, resp.User.Moderation)
	require.Equal(t, 1, resp.UnsignedTweetsCount)
	texts := map[string]string{}
	for _, tweet := range restored.created {
		texts[tweet.Id] = tweet.Text
		require.Nil(t, tweet.Moderation)
	}
	require.Equal(t, map[string]string{"t1": "one, edited", "t2": "two"}, texts)
}
