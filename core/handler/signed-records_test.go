//nolint:all
package handler

import (
	"slices"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voice"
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
		signed, err := identity.NewVerifier(signerNodeIds...).VerifyTweet(tweets[0].SignedRecord)
		require.NoError(t, err)
		require.Equal(t, "edited text", signed.Text)
		require.True(t, signed.UpdatedAt.Equal(edited))
		require.Nil(t, tweets[1].SignedRecord, "the owner never signs another author's tweet")
	})

	t.Run("one tweet", func(t *testing.T) {
		repo := stubTweetRepo{getFn: func(string, string) (domain.Tweet, error) { return own, nil }}
		resp, err := StreamGetTweetHandler(repo, auth, stubTweetUserRepo{}, stubStreamer{})(
			marshal(t, event.GetTweetEvent{UserId: "user", TweetId: "t1"}), nil)
		require.NoError(t, err)
		_, err = identity.NewVerifier(signerNodeIds...).VerifyTweet(resp.(domain.Tweet).SignedRecord)
		require.NoError(t, err)
	})

	t.Run("a new tweet to followers", func(t *testing.T) {
		var published domain.Tweet
		broadcaster := stubTweetBroadcaster{publishFn: func(_, _ string, bt []byte) error { return json.Unmarshal(bt, &published) }}
		h := StreamNewTweetHandler(broadcaster, auth, stubTweetRepo{createFn: func(_ string, tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "new"
			return tweet, nil
		}}, stubTimelineRepo{}, stubFollowChecker{}, stubTweetUserRepo{}, stubModerationNotifier{}, stubStreamer{}, nil, &voice.Voices{})
		_, err := h(marshal(t, event.NewTweetEvent{UserId: "user", Text: "hello"}), nil)
		require.NoError(t, err)
		signed, err := identity.NewVerifier(signerNodeIds...).VerifyTweet(published.SignedRecord)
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
		signed, err := identity.NewVerifier(signerNodeIds...).VerifyProfile(resp.(domain.User).SignedRecord)
		require.NoError(t, err)
		require.Equal(t, "alice", signed.Username)
		require.Empty(t, signed.Network)
	})
}

func TestAPeerKeepsTheSignedProfileThroughItsOwnMerges(t *testing.T) {
	users := newMemoryUserRepo(t)
	account := domain.User{Id: "user", NodeId: testSignerID.String(), Username: "alice", Bio: "cats"}
	sign := func(u domain.User) domain.User {
		signed, err := identity.NewSigner(testSignerKey).SignProfile(u)
		require.NoError(t, err)
		u.SignedRecord = signed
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
	signed, err := identity.NewVerifier(signerNodeIds...).VerifyProfile(kept.SignedRecord)
	require.NoError(t, err)
	require.Empty(t, signed.Bio, "the signed profile is the user's last word")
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
	require.Equal(t, 1, resp.SkippedTweetsCount)
	texts := map[string]string{}
	for _, tweet := range restored.created {
		texts[tweet.Id] = tweet.Text
		require.Nil(t, tweet.Moderation)
	}
	require.Equal(t, map[string]string{"t1": "one, edited", "t2": "two"}, texts)
}
