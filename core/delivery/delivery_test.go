// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package delivery

import (
	"testing"

	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type fakeTweets struct {
	statuses map[string]string
}

func (f *fakeTweets) SetStatus(rootId, tweetId, status string) (domain.Tweet, error) {
	if _, ok := f.statuses[rootId+"/"+tweetId]; !ok {
		return domain.Tweet{}, database.ErrTweetNotFound
	}
	f.statuses[rootId+"/"+tweetId] = status
	return domain.Tweet{Id: tweetId, Status: status}, nil
}

type fakeTimeline struct {
	tweets map[string]domain.Tweet
}

func (f *fakeTimeline) Exists(userId, tweetId string) (bool, error) {
	_, ok := f.tweets[userId+"/"+tweetId]
	return ok, nil
}

func (f *fakeTimeline) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	f.tweets[userId+"/"+tweet.Id] = tweet
	return nil
}

type fakeChat struct {
	statuses map[string]string
}

func (f *fakeChat) SetMessageStatus(chatId, id, status string) error {
	f.statuses[chatId+"/"+id] = status
	return nil
}

func TestTrackerSetStatus(t *testing.T) {
	owner := "owner-1"
	parent := "parent-1"
	tweets := &fakeTweets{statuses: map[string]string{"parent-1/reply-1": "", "owner-1/retweet-1": ""}}
	timeline := &fakeTimeline{tweets: map[string]domain.Tweet{"owner-1/retweet-1": {Id: "retweet-1"}}}
	chat := &fakeChat{statuses: map[string]string{}}
	tracker := NewTracker(tweets, timeline, chat)

	reply, _ := json.Marshal(domain.Tweet{Id: "reply-1", ParentId: &parent})
	require.NoError(t, tracker.SetStatus(event.PUBLIC_POST_REPLY, reply, domain.StatusDelivered))
	require.Equal(t, domain.StatusDelivered, tweets.statuses["parent-1/reply-1"])

	retweet, _ := json.Marshal(domain.Tweet{Id: "retweet-1", RetweetedBy: &owner})
	require.NoError(t, tracker.SetStatus(event.PUBLIC_POST_RETWEET, retweet, domain.StatusExpired))
	require.Equal(t, domain.StatusExpired, timeline.tweets["owner-1/retweet-1"].Status)

	msg, _ := json.Marshal(domain.ChatMessage{Id: "msg-1", ChatId: "chat-1"})
	require.NoError(t, tracker.SetStatus(event.PUBLIC_POST_MESSAGE, msg, domain.StatusDelivered))
	require.Equal(t, domain.StatusDelivered, chat.statuses["chat-1/msg-1"])

	missing, _ := json.Marshal(domain.Tweet{Id: "gone", ParentId: &parent})
	require.NoError(t, tracker.SetStatus(event.PUBLIC_POST_REPLY, missing, domain.StatusDelivered))
}
