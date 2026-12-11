//nolint:all
package handler

import (
	"testing"

	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type deliveryTweets struct{ statuses map[string]string }

func (d *deliveryTweets) SetStatus(rootId, tweetId, status string) (domain.Tweet, error) {
	if _, ok := d.statuses[rootId+"/"+tweetId]; !ok {
		return domain.Tweet{}, database.ErrTweetNotFound
	}
	d.statuses[rootId+"/"+tweetId] = status
	return domain.Tweet{Id: tweetId, Status: status}, nil
}

type deliveryTimeline struct{ tweets map[string]domain.Tweet }

func (d *deliveryTimeline) Exists(userId, tweetId string) (bool, error) {
	_, ok := d.tweets[userId+"/"+tweetId]
	return ok, nil
}

func (d *deliveryTimeline) AddTweetToTimeline(userId string, tweet domain.Tweet) error {
	d.tweets[userId+"/"+tweet.Id] = tweet
	return nil
}

type deliveryChat struct{ statuses map[string]string }

func (d *deliveryChat) SetMessageStatus(chatId, id, status string) error {
	d.statuses[chatId+"/"+id] = status
	return nil
}

func TestStreamDeliveryHandler(t *testing.T) {
	owner, parent := "owner-1", "parent-1"
	tweets := &deliveryTweets{statuses: map[string]string{"parent-1/reply-1": "", "owner-1/retweet-1": ""}}
	timeline := &deliveryTimeline{tweets: map[string]domain.Tweet{"owner-1/retweet-1": {Id: "retweet-1"}}}
	chat := &deliveryChat{statuses: map[string]string{}}
	h := StreamDeliveryHandler(tweets, timeline, chat)

	deliver := func(path string, body any, isDelivered bool) (any, error) {
		payload, _ := json.Marshal(body)
		buf, _ := json.Marshal(event.DeliveryEvent{Path: path, Body: payload, IsDelivered: isDelivered})
		return h(buf, nil)
	}

	resp, err := deliver(event.PUBLIC_POST_REPLY, domain.Tweet{Id: "reply-1", ParentId: &parent}, true)
	require.NoError(t, err)
	require.Equal(t, event.Accepted, resp)
	require.Equal(t, domain.StatusDelivered, tweets.statuses["parent-1/reply-1"])

	_, err = deliver(event.PUBLIC_POST_RETWEET, domain.Tweet{Id: "retweet-1", RetweetedBy: &owner}, false)
	require.NoError(t, err)
	require.Equal(t, domain.StatusExpired, timeline.tweets["owner-1/retweet-1"].Status)

	_, err = deliver(event.PUBLIC_POST_MESSAGE, domain.ChatMessage{Id: "m1", ChatId: "c1"}, true)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDelivered, chat.statuses["c1/m1"])

	_, err = deliver(event.PUBLIC_POST_REPLY, domain.Tweet{Id: "gone", ParentId: &parent}, true)
	require.NoError(t, err, "a write whose tweet is gone is not an error")
}
