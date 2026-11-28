// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testUsername = "owner"
	testPassword = "Owner1234$"
)

type fakeAuth struct{ logins int }

func (f *fakeAuth) AuthLogin(event.LoginEvent, security.PSK) (event.LoginResponse, error) {
	f.logins++
	return event.LoginResponse{UserId: "owner-id", Token: "pairing-token", PSK: "test-psk"}, nil
}

func (f *fakeAuth) PrivateKey() ed25519.PrivateKey { return nil }
func (f *fakeAuth) IsAuthenticated() bool          { return f.logins > 0 }

type fakeNode struct {
	calls []stream.WarpRoute
	last  any
}

func (n *fakeNode) SelfStream(_, _ warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	n.calls = append(n.calls, path)
	n.last = data
	return []byte(`{"ok":true}`), nil
}

func testKey(t *testing.T) func() ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	return func() ed25519.PrivateKey { return priv }
}

func startedAuth(t *testing.T) (*Auth, *fakeAuth) {
	t.Helper()
	inner := &fakeAuth{}
	a := NewAuth(inner, testUsername, testPassword)
	require.NoError(t, a.Start(nil))
	return a, inner
}

func TestAuth_RefusesLoginsUntilSignedIn(t *testing.T) {
	_, err := NewAuth(&fakeAuth{}, testUsername, testPassword).AuthLogin(event.LoginEvent{}, nil)
	assert.ErrorIs(t, err, ErrStarting)
}

func TestAuth_GuestEntersWithoutPasswordButGetsNoPairingSecrets(t *testing.T) {
	a, inner := startedAuth(t)

	resp, err := a.AuthLogin(event.LoginEvent{Username: "guest"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "owner-id", resp.UserId)
	assert.Empty(t, resp.Token)
	assert.Empty(t, resp.PSK)
	assert.True(t, a.IsAuthenticated())
	assert.Equal(t, 1, inner.logins, "guests never reach the real sign-in")
}

func TestAuth_OwnerGetsThePairingSecrets(t *testing.T) {
	a, _ := startedAuth(t)

	resp, err := a.AuthLogin(event.LoginEvent{Username: testUsername, Password: testPassword}, nil)
	require.NoError(t, err)
	assert.Equal(t, "pairing-token", resp.Token)
	assert.Equal(t, "test-psk", resp.PSK)
}

func TestNode_RefusesBlockedRoutes(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, testKey(t))

	for path := range blocked {
		body, err := n.SelfStream("", "", path, event.Message{})
		require.NoError(t, err)
		var e event.ResponseError
		require.NoError(t, json.Unmarshal(body, &e))
		assert.Equal(t, http.StatusForbidden, e.Code, path)
	}
	assert.Empty(t, inner.calls)
}

func TestNode_SettingsWritesChangeNothing(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, testKey(t))

	settings := json.RawMessage(`{"bootstrap":["/ip4/1.2.3.4/tcp/1"]}`)
	body, err := n.SelfStream("", "", event.PRIVATE_POST_SETTINGS_NETWORK, event.Message{Body: settings})
	require.NoError(t, err)
	assert.JSONEq(t, string(settings), string(body))
	assert.Empty(t, inner.calls, "the write never reaches the node")

	body, err = n.SelfStream("", "", event.PRIVATE_GET_SETTINGS_NETWORK, event.Message{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(body), "reads show the node's real settings")
}

func TestNode_WalletAndSponsoredTweetsReachTheNode(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, testKey(t))

	paths := []stream.WarpRoute{
		event.PRIVATE_POST_TWEET,
		event.PRIVATE_POST_WALLET_SEND,
		event.PRIVATE_POST_SPONSORED_TWEET,
		event.PRIVATE_GET_SPONSORED_QUOTE,
		event.PRIVATE_POST_SPONSORED_ORDER,
	}
	for _, path := range paths {
		_, err := n.SelfStream("", "", path, event.Message{})
		require.NoError(t, err)
	}
	assert.Equal(t, paths, inner.calls)
}

func TestServeIsDemo(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeIsDemo(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, PathIsDemo, nil))
	assert.Equal(t, "true", rec.Body.String())
}

func TestNode_RepliesToOtherNetworksStayOnThisNode(t *testing.T) {
	inner := &fakeNode{}
	key := testKey(t)
	n := NewNode(inner, key)

	reply := event.Message{
		Destination: event.PRIVATE_POST_TWEET,
		Body:        json.RawMessage(`{"root_id":"r1","parent_id":"p1","parent_user_id":"alice@mastodon.social","user_id":"owner-id","text":"hi"}`),
		Timestamp:   time.Now(),
	}
	reply.Signature = security.Sign(key(), reply.SigningBytes())

	_, err := n.SelfStream("", "", event.PRIVATE_POST_TWEET, reply)
	require.NoError(t, err)

	sent := inner.last.(event.Message)
	assert.JSONEq(t, `{"root_id":"r1","parent_id":"p1","user_id":"owner-id","text":"hi"}`, string(sent.Body),
		"the reply still reaches the node, but with no author to forward it to")
	assert.NoError(t, security.VerifySignature(key().Public().(ed25519.PublicKey), sent.SigningBytes(), sent.Signature),
		"the changed body is signed again")
}

func TestNode_OtherTweetsAndRepliesPassUnchanged(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, testKey(t))

	for _, body := range []string{
		`{"user_id":"owner-id","text":"a tweet"}`,
		`{"parent_id":"p1","parent_user_id":"01M7SY3MXXXXXXXXXXXXXXXXXX","text":"a reply to warpnet"}`,
	} {
		msg := event.Message{Destination: event.PRIVATE_POST_TWEET, Body: json.RawMessage(body), Signature: "sig"}
		_, err := n.SelfStream("", "", event.PRIVATE_POST_TWEET, msg)
		require.NoError(t, err)
		assert.Equal(t, msg, inner.last, body)
	}
}

// threadNode answers a thread read from the gateway when root_user_id is set
// and from the local index otherwise.
type threadNode struct{ reads []string }

func (n *threadNode) SelfStream(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, data any) ([]byte, error) {
	var ev event.GetAllTweetsEvent
	_ = json.Unmarshal(data.(event.Message).Body, &ev)
	if ev.RootUserId != "" {
		n.reads = append(n.reads, "gateway")
		return json.Marshal(event.TweetsResponse{Cursor: "next", UserId: "p1", Tweets: []domain.Tweet{{Id: "m1", Text: "from mastodon"}}})
	}
	n.reads = append(n.reads, "local")
	return json.Marshal(event.TweetsResponse{Cursor: "end", UserId: "p1", Tweets: []domain.Tweet{{Id: "own1", Text: "kept here"}, {Id: "m1"}}})
}

func TestNode_ThreadsFromOtherNetworksShowTheRepliesKeptHere(t *testing.T) {
	inner := &threadNode{}
	n := NewNode(inner, testKey(t))

	read := func(body string) event.TweetsResponse {
		msg := event.Message{Destination: event.PUBLIC_GET_TWEETS, Body: json.RawMessage(body), Timestamp: time.Now()}
		bt, err := n.SelfStream("", "", event.PUBLIC_GET_TWEETS, msg)
		require.NoError(t, err)
		var resp event.TweetsResponse
		require.NoError(t, json.Unmarshal(bt, &resp))
		return resp
	}

	first := read(`{"root_id":"r1","parent_id":"p1","root_user_id":"alice@mastodon.social"}`)
	assert.Equal(t, []string{"own1", "m1"}, []string{first.Tweets[0].Id, first.Tweets[1].Id})
	assert.Len(t, first.Tweets, 2, "a reply both sides know is listed once")
	assert.Equal(t, "next", first.Cursor, "paging follows the gateway")

	inner.reads = nil
	next := read(`{"root_id":"r1","parent_id":"p1","root_user_id":"alice@mastodon.social","cursor":"next"}`)
	assert.Len(t, next.Tweets, 1, "later pages come from the gateway alone")
	assert.Equal(t, []string{"gateway"}, inner.reads)
}
