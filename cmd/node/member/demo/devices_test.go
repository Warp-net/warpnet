// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"io"
	"net/http"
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

type fakeHost map[warpnet.WarpProtocolID]warpnet.StreamHandler

func (h fakeHost) SetStreamHandler(pid warpnet.WarpProtocolID, handler warpnet.StreamHandler) {
	h[pid] = handler
}

type fakeDevices []string

func (d fakeDevices) GetNodeIDs() ([]string, error) { return d, nil }

const (
	nodePeer   warpnet.WarpPeerID = "node"
	devicePeer warpnet.WarpPeerID = "device"
	otherPeer  warpnet.WarpPeerID = "other"
)

// call sends a peer's request the way libp2p hands it to the node.
func (h fakeHost) call(t *testing.T, from warpnet.WarpPeerID, path stream.WarpRoute, body any) []byte {
	t.Helper()
	handler, ok := h[path.ProtocolID()]
	require.True(t, ok, "%s is not served", path)
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := json.Marshal(event.Message{MessageId: "id", Body: raw, Signature: "sig", Timestamp: time.Now()})
	require.NoError(t, err)

	server, client := stream.NewLoopbackStream(nodePeer, from, path.ProtocolID())
	go handler(server)
	_, err = client.Write(req)
	require.NoError(t, err)
	require.NoError(t, client.CloseWrite())
	resp, err := io.ReadAll(client)
	if err != nil {
		require.ErrorIs(t, err, io.ErrClosedPipe)
	}
	return resp
}

func TestNode_PairedPhonesKeepTheRules(t *testing.T) {
	inner := &fakeNode{}
	host := fakeHost{}
	NewNode(inner, "owner-id").ServeDevices(host, fakeDevices{devicePeer.String()})

	_, pairing := host[event.PRIVATE_POST_PAIR]
	assert.False(t, pairing, "pairing stays with the node")

	var tweet domain.Tweet
	require.NoError(t, json.Unmarshal(host.call(t, devicePeer, event.PRIVATE_POST_TWEET, domain.Tweet{UserId: "owner-id", Text: "hi"}), &tweet))
	assert.NotEmpty(t, tweet.Id)
	assert.Empty(t, inner.calls, "the phone's tweet stays in memory")

	var refused event.ResponseError
	require.NoError(t, json.Unmarshal(host.call(t, devicePeer, event.PRIVATE_POST_UPDATE, struct{}{}), &refused))
	assert.Equal(t, http.StatusForbidden, refused.Code)

	var timeline event.TweetsResponse
	require.NoError(t, json.Unmarshal(host.call(t, devicePeer, event.PRIVATE_GET_TIMELINE, event.GetAllTweetsEvent{}), &timeline))
	require.Len(t, timeline.Tweets, 1)
	assert.Equal(t, tweet.Id, timeline.Tweets[0].Id)

	assert.Equal(t, []stream.WarpRoute{event.PRIVATE_GET_TIMELINE}, inner.calls)
	assert.Equal(t, devicePeer, inner.from, "the node checks the phone, not itself")
	msg, ok := inner.last.(event.Message)
	require.True(t, ok)
	assert.Equal(t, "sig", msg.Signature, "the phone's signature reaches the node's checks")
}

func TestNode_OtherPeersGetTheNodesOwnAnswers(t *testing.T) {
	inner := &fakeNode{}
	host := fakeHost{}
	n := NewNode(inner, "owner-id")
	n.ServeDevices(host, fakeDevices{devicePeer.String()})
	host.call(t, devicePeer, event.PRIVATE_POST_TWEET, domain.Tweet{UserId: "owner-id", Text: "hi"})

	body := host.call(t, otherPeer, event.PUBLIC_GET_TWEETS, event.GetAllTweetsEvent{UserId: "owner-id"})
	assert.JSONEq(t, `{"ok":true}`, string(body), "no guest tweets for other nodes")
	assert.Equal(t, otherPeer, inner.from)
	_, isRaw := inner.last.([]byte)
	assert.True(t, isRaw, "their request reaches the node as they signed it")

	host.call(t, otherPeer, event.PRIVATE_POST_TWEET, domain.Tweet{UserId: "owner-id", Text: "spam"})
	assert.Equal(t, stream.WarpRoute(event.PRIVATE_POST_TWEET), inner.calls[len(inner.calls)-1], "the node refuses an unpaired peer itself")
	assert.Len(t, n.tweets.roots(""), 1)
}
