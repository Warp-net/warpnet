// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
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

type userNode struct{ fakeNode }

func (n *userNode) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	_, _ = n.fakeNode.SelfStream(from, to, path, data)
	return json.Marshal(domain.User{Id: "owner-id", Username: "Anonymous", Bio: "node bio", TweetsCount: 3})
}

func TestNode_ProfileEditsStayInMemory(t *testing.T) {
	inner := &userNode{}
	n := NewNode(inner, "owner-id")
	now := time.Now()
	n.profile.now = func() time.Time { return now }

	edit := json.RawMessage(`{"username":"Visitor","avatar_key":"avatar","background_image_key":"header","bio":""}`)
	var saved domain.User
	body, err := n.SelfStream("", "", event.PRIVATE_POST_USER, event.Message{Body: edit})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &saved))
	assert.Equal(t, "owner-id", saved.Id)
	assert.Equal(t, "avatar", saved.AvatarKey)
	assert.Empty(t, inner.calls, "the edit never reaches the node")

	read := func() domain.User {
		body, err := n.SelfStream("", "", event.PUBLIC_GET_USER, event.Message{Body: json.RawMessage(`{"user_id":"owner-id"}`)})
		require.NoError(t, err)
		var u domain.User
		require.NoError(t, json.Unmarshal(body, &u))
		return u
	}
	u := read()
	assert.Equal(t, "Visitor", u.Username)
	assert.Equal(t, "avatar", u.AvatarKey)
	assert.Equal(t, "header", u.BackgroundImageKey)
	assert.Empty(t, u.Bio, "a cleared bio stays cleared")
	assert.Equal(t, int64(3), u.TweetsCount, "the rest comes from the node")

	now = now.Add(guestTweetTTL + time.Minute)
	assert.Equal(t, "Anonymous", read().Username, "the edit expires")
}
