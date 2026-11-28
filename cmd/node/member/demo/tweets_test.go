// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// feedNode is a node holding one stored tweet, "stored", with two replies.
type feedNode struct{ calls []stream.WarpRoute }

func (n *feedNode) SelfStream(_, _ warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	n.calls = append(n.calls, path)
	if path == event.PUBLIC_GET_TWEET_STATS {
		var ev event.GetTweetStatsEvent
		_ = json.Unmarshal(data.(event.Message).Body, &ev)
		return json.Marshal(event.TweetStatsResponse{TweetId: ev.TweetId, RepliesCount: 2})
	}
	return json.Marshal(event.TweetsResponse{Cursor: "next", Tweets: []domain.Tweet{{Id: "stored", UserId: "owner-id"}}})
}

func call(t *testing.T, n Node, path stream.WarpRoute, body string) []byte {
	t.Helper()
	bt, err := n.SelfStream("", "", path, event.Message{Destination: string(path), Body: json.RawMessage(body)})
	require.NoError(t, err)
	return bt
}

func post(t *testing.T, n Node, path stream.WarpRoute, body string) domain.Tweet {
	t.Helper()
	var tw domain.Tweet
	require.NoError(t, json.Unmarshal(call(t, n, path, body), &tw))
	require.NotEmpty(t, tw.Id)
	return tw
}

func ids(t *testing.T, bt []byte) []string {
	t.Helper()
	var resp event.TweetsResponse
	require.NoError(t, json.Unmarshal(bt, &resp))
	out := make([]string, 0, len(resp.Tweets))
	for _, tw := range resp.Tweets {
		out = append(out, tw.Id)
	}
	return out
}

func TestNode_GuestTweetsNeverReachTheNode(t *testing.T) {
	inner := &feedNode{}
	n := NewNode(inner, "owner-id")

	post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"hello"}`)
	post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"hi","parent_id":"p1","root_id":"p1","parent_user_id":"alice@mastodon.social"}`)
	post(t, n, event.PRIVATE_POST_SPONSORED_TWEET, `{"user_id":"owner-id","text":"paid","price":{"amount":1}}`)

	assert.Empty(t, inner.calls, "not stored, not sent to followers, not forwarded to other networks")
}

func TestNode_RefusesEmptyAndOverlongTweets(t *testing.T) {
	n := NewNode(&feedNode{}, "owner-id")
	for _, body := range []string{`{"user_id":"owner-id","text":""}`, `{"text":"no author"}`, `{"user_id":"owner-id","text":"` + strings.Repeat("a", tweetBytesLimit+1) + `"}`} {
		var e event.ResponseError
		require.NoError(t, json.Unmarshal(call(t, n, event.PRIVATE_POST_TWEET, body), &e))
		assert.Equal(t, http.StatusBadRequest, e.Code)
	}
	assert.Empty(t, n.tweets.roots(""))
}

func TestNode_GuestTweetsShowAlongsideTheNodes(t *testing.T) {
	inner := &feedNode{}
	n := NewNode(inner, "owner-id")

	mine := post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"hello"}`)
	onStored := post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"re","parent_id":"stored","root_id":"stored"}`)
	onMine := post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"re","parent_id":"`+mine.Id+`","root_id":"`+mine.Id+`"}`)

	assert.Equal(t, []string{mine.Id, "stored"}, ids(t, call(t, n, event.PRIVATE_GET_TIMELINE, `{"user_id":"owner-id"}`)))
	assert.Equal(t, []string{"stored"}, ids(t, call(t, n, event.PRIVATE_GET_TIMELINE, `{"user_id":"owner-id","cursor":"next"}`)),
		"later pages are the node's alone")
	assert.Equal(t, []string{mine.Id, "stored"}, ids(t, call(t, n, event.PUBLIC_GET_TWEETS, `{"user_id":"owner-id"}`)))
	assert.Equal(t, []string{"stored"}, ids(t, call(t, n, event.PUBLIC_GET_TWEETS, `{"user_id":"someone-else"}`)))
	assert.Equal(t, []string{onStored.Id, "stored"}, ids(t, call(t, n, event.PUBLIC_GET_TWEETS, `{"root_id":"stored"}`)))
	assert.Equal(t, []string{onMine.Id, "stored"}, ids(t, call(t, n, event.PUBLIC_GET_TWEETS, `{"root_id":"`+mine.Id+`","parent_id":"`+mine.Id+`"}`)))

	var got domain.Tweet
	require.NoError(t, json.Unmarshal(call(t, n, event.PUBLIC_GET_TWEET, `{"tweet_id":"`+mine.Id+`"}`), &got))
	assert.Equal(t, "hello", got.Text)

	var stats event.TweetStatsResponse
	require.NoError(t, json.Unmarshal(call(t, n, event.PUBLIC_GET_TWEET_STATS, `{"tweet_id":"stored"}`), &stats))
	assert.Equal(t, uint64(3), stats.RepliesCount, "the node's two replies and the guest's one")
	calls := len(inner.calls)
	require.NoError(t, json.Unmarshal(call(t, n, event.PUBLIC_GET_TWEET_STATS, `{"tweet_id":"`+mine.Id+`"}`), &stats))
	assert.Equal(t, uint64(1), stats.RepliesCount)
	assert.Len(t, inner.calls, calls, "a guest's tweet has no stats on the node")
}

func TestNode_GuestsEditOnlyTheirOwnTweets(t *testing.T) {
	inner := &feedNode{}
	n := NewNode(inner, "owner-id")
	mine := post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"hello"}`)

	edited := post(t, n, event.PRIVATE_POST_TWEET_EDIT, `{"tweet_id":"`+mine.Id+`","user_id":"owner-id","text":"edited"}`)
	assert.Equal(t, "edited", edited.Text)

	var e event.ResponseError
	require.NoError(t, json.Unmarshal(call(t, n, event.PRIVATE_POST_TWEET_EDIT, `{"tweet_id":"stored","user_id":"owner-id","text":"defaced"}`), &e))
	assert.Equal(t, http.StatusForbidden, e.Code, "the account's stored tweets can't be rewritten")
	assert.Empty(t, inner.calls)
}

func TestGuestTweets_ExpireAndAreCapped(t *testing.T) {
	g := newGuestTweets()
	now := time.Now()
	g.now = func() time.Time { return now }

	g.add(domain.Tweet{UserId: "u", Text: "old"})
	now = now.Add(guestTweetTTL + time.Minute)
	assert.Empty(t, g.roots(""), "gone after the TTL")

	for range maxGuestTweets + 5 {
		g.add(domain.Tweet{UserId: "u", Text: "t"})
	}
	assert.Len(t, g.roots(""), maxGuestTweets)
}

func TestNode_GuestsDeleteOnlyTheirOwnTweets(t *testing.T) {
	inner := &feedNode{}
	n := NewNode(inner, "owner-id")
	mine := post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"hello"}`)
	post(t, n, event.PRIVATE_POST_TWEET, `{"user_id":"owner-id","text":"re","parent_id":"`+mine.Id+`","root_id":"`+mine.Id+`"}`)

	assert.JSONEq(t, event.Accepted, string(call(t, n, event.PRIVATE_DELETE_TWEET, `{"tweet_id":"`+mine.Id+`","user_id":"owner-id"}`)))
	_, ok := n.tweets.get(mine.Id)
	assert.False(t, ok)
	assert.Empty(t, n.tweets.replies(mine.Id), "its replies go with it")

	var e event.ResponseError
	require.NoError(t, json.Unmarshal(call(t, n, event.PRIVATE_DELETE_TWEET, `{"tweet_id":"stored","user_id":"owner-id"}`), &e))
	assert.Equal(t, http.StatusForbidden, e.Code, "the account's stored tweets stay")
	assert.Empty(t, inner.calls)
}
