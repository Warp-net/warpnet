//nolint:all
package handler

import (
	"errors"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

const (
	mentionOwner = "01J00000000000000000000001"
	mentionBob   = "01J00000000000000000000002"
)

// mentionUsers serves one user per page, so a lookup has to follow the cursor.
type mentionUsers struct {
	stubTweetUserRepo
	users []domain.User
}

func newMentionUsers(users ...domain.User) mentionUsers {
	return mentionUsers{
		stubTweetUserRepo: stubTweetUserRepo{getFn: func(id string) (domain.User, error) {
			for _, u := range users {
				if u.Id == id {
					return u, nil
				}
			}
			return domain.User{}, database.ErrUserNotFound
		}},
		users: users,
	}
}

func (m mentionUsers) GetBatch(...string) ([]domain.User, error) { return nil, nil }

func (m mentionUsers) Search(_ string, _ *uint64, cursor *string) ([]domain.User, string, error) {
	i := len(*cursor)
	if i >= len(m.users) {
		return nil, event.EndCursor, nil
	}
	return m.users[i : i+1], *cursor + "x", nil
}

func TestMentionedUsers(t *testing.T) {
	repo := newMentionUsers(
		domain.User{Id: mentionBob, Username: "Bob"},
		domain.User{Id: "alice-1", Username: "alice"},
		domain.User{Id: "alice-2", Username: "Alice"},
		domain.User{Id: "alice-3", Username: "alice_cooper"},
		domain.User{Id: "ivan", Username: "Иван"},
	)
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"no mention":                    {"hello world", nil},
		"a user id":                     {"hi @" + mentionBob, []string{mentionBob}},
		"a username in any case":        {"@bob, hi", []string{mentionBob}},
		"a sentence end":                {"ask @bob.", []string{mentionBob}},
		"the same user twice":           {"@bob @BOB @" + mentionBob, []string{mentionBob}},
		"everyone sharing the username": {"@alice", []string{"alice-1", "alice-2"}},
		"several mentions":              {"@bob @ivan (@Иван)", []string{mentionBob, "ivan"}},
		"an email":                      {"bob@bob", nil},
		"a bridged handle":              {"@bob@mastodon.social", nil},
		"a link":                        {"https://medium.com/@bob", nil},
		"nobody known":                  {"@nobody", nil},
	} {
		t.Run(name, func(t *testing.T) {
			var inTweet, inQuote []string
			for _, u := range listMentioned(repo, tc.text) {
				inTweet = append(inTweet, u.Id)
			}
			for _, u := range listMentionedInQuote(repo, tc.text) {
				inQuote = append(inQuote, u.Id)
			}
			require.Equal(t, tc.want, inTweet)
			require.Equal(t, tc.want, inQuote)
		})
	}
}

func TestOwnTweetReachesTheMentioned(t *testing.T) {
	const text = "hi @" + mentionBob + " @carol @" + mentionOwner + " @masto"
	users := newMentionUsers(
		domain.User{Id: mentionOwner, Username: "owner", NodeId: senderNodeId},
		domain.User{Id: mentionBob, Username: "bob", NodeId: "node-of-bob"},
		domain.User{Id: "carol", Username: "carol", NodeId: "node-of-carol"},
		domain.User{Id: "masto", Username: "masto", NodeId: "gw", Network: bridge.MastodonNetwork},
	)
	carol, parentId := "carol", "parent-1"

	mentions := func(t *testing.T, calls <-chan forwardCall) map[string]event.MentionEvent {
		t.Helper()
		got := map[string]event.MentionEvent{}
		for {
			select {
			case call := <-calls:
				if call.path != event.PUBLIC_POST_MENTION {
					continue
				}
				var ev event.MentionEvent
				require.NoError(t, json.Unmarshal(call.body, &ev))
				got[call.nodeId] = ev
			case <-time.After(100 * time.Millisecond):
				return got
			}
		}
	}
	newTweet := func(streamer stubStreamer) warpnet.WarpHandlerFunc {
		return StreamNewTweetHandler(
			stubTweetBroadcaster{}, stubAuth{owner: domain.Owner{UserId: mentionOwner}}, stubTweetRepo{}, stubTimelineRepo{},
			stubFollowChecker{following: true}, users, stubModerationNotifier{}, streamer, nil, &voice.Voices{},
		)
	}

	t.Run("a tweet", func(t *testing.T) {
		streamer, calls := replyForwardStreamer(mentionOwner)
		_, err := newTweet(streamer)(marshal(t, event.NewTweetEvent{Id: "t1", UserId: mentionOwner, Text: text}), nil)
		require.NoError(t, err)
		want := event.MentionEvent{UserId: mentionOwner, TweetId: "tweet-new"} // the stored id
		require.Equal(t, map[string]event.MentionEvent{"node-of-bob": want, "node-of-carol": want}, mentions(t, calls))
	})

	t.Run("a followee's tweet is left to its author", func(t *testing.T) {
		streamer, calls := replyForwardStreamer(mentionOwner)
		_, err := newTweet(streamer)(marshal(t, event.NewTweetEvent{Id: "t1", UserId: "dave", Text: text}), nil)
		require.NoError(t, err)
		require.Empty(t, mentions(t, calls))
	})

	t.Run("a reply skips the parent author, who gets the reply notice", func(t *testing.T) {
		streamer, calls := replyForwardStreamer(mentionOwner)
		_, err := newTweet(streamer)(marshal(t, event.NewTweetEvent{
			Id: "r1", UserId: mentionOwner, Text: text, RootId: parentId, ParentId: &parentId, ParentUserId: &carol,
		}), nil)
		require.NoError(t, err)
		require.Equal(t, map[string]event.MentionEvent{
			"node-of-bob": {UserId: mentionOwner, TweetId: "r1", ParentId: parentId},
		}, mentions(t, calls))
	})

	t.Run("a quote skips the quoted author", func(t *testing.T) {
		streamer, calls := replyForwardStreamer(mentionOwner)
		quoted, owner := "t9", mentionOwner
		h := StreamNewReTweetHandler(users, stubReTweetRepo{newRetweetFn: func(tweet domain.Tweet) (domain.Tweet, error) {
			tweet.Id = "q1"
			return tweet, nil
		}}, stubTimelineRepo{}, stubModerationNotifier{}, streamer, &voice.Voices{})
		_, err := h(marshal(t, event.NewRetweetEvent{
			Id: quoted, UserId: owner, RetweetedBy: &owner, Text: text, QuotedTweetId: &quoted, QuotedUserId: &carol,
		}), senderConn(t))
		require.NoError(t, err)
		require.Equal(t, map[string]event.MentionEvent{
			"node-of-bob": {UserId: mentionOwner, TweetId: "q1"},
		}, mentions(t, calls))
	})
}

func TestStreamMentionHandler(t *testing.T) {
	bobs := newMentionUsers(domain.User{Id: mentionBob, Username: "bob", NodeId: senderNodeId})
	streamer := stubStreamer{nodeInfo: warpnet.NodeInfo{OwnerId: mentionOwner}}
	valid := event.MentionEvent{UserId: mentionBob, TweetId: "r1", ParentId: "p1"}

	t.Run("notifies the owner", func(t *testing.T) {
		var got []domain.Notification
		h := StreamMentionHandler(bobs, stubModerationNotifier{addFn: func(n domain.Notification) error {
			got = append(got, n)
			return nil
		}}, streamer)
		resp, err := h(marshal(t, valid), senderConn(t))
		require.NoError(t, err)
		require.Equal(t, event.Accepted, resp)
		require.Equal(t, []domain.Notification{{
			Type: domain.NotificationMentionType, Text: "bob mentioned you",
			RecepientId: mentionOwner, ActorId: mentionBob, TweetId: "r1", ParentId: "p1",
		}}, got)
	})

	silent := stubModerationNotifier{addFn: func(domain.Notification) error {
		t.Error("unexpected notification")
		return nil
	}}

	t.Run("rejects a mention another node signs for the author", func(t *testing.T) {
		impostor := newMentionUsers(domain.User{Id: mentionBob, Username: "bob", NodeId: "node-of-bob"})
		_, err := StreamMentionHandler(impostor, silent, streamer)(marshal(t, valid), senderConn(t))
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("rejects a malformed event", func(t *testing.T) {
		h := StreamMentionHandler(bobs, silent, streamer)
		for _, body := range [][]byte{
			[]byte("{"),
			marshal(t, event.MentionEvent{TweetId: "r1"}),
			marshal(t, event.MentionEvent{UserId: mentionBob}),
		} {
			_, err := h(body, senderConn(t))
			require.Error(t, err)
		}
	})

	t.Run("a storage failure reaches the sender", func(t *testing.T) {
		errStore := errors.New("store down")
		h := StreamMentionHandler(bobs, stubModerationNotifier{addFn: func(domain.Notification) error { return errStore }}, streamer)
		_, err := h(marshal(t, valid), senderConn(t))
		require.ErrorIs(t, err, errStore)
	})
}
