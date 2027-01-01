// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAuth struct {
	logins int
	login  event.LoginEvent
}

func (f *fakeAuth) AuthLogin(ev event.LoginEvent, _ security.PSK) (event.LoginResponse, error) {
	f.logins++
	f.login = ev
	return event.LoginResponse{UserId: "owner-id", Token: "pairing-token", PSK: "test-psk", RecoveryPhrase: "demo words"}, nil
}

func (f *fakeAuth) PrivateKey() ed25519.PrivateKey { return nil }
func (f *fakeAuth) IsAuthenticated() bool          { return f.logins > 0 }

type fakeNode struct {
	calls []stream.WarpRoute
	last  any
	from  warpnet.WarpPeerID
}

func (n *fakeNode) SelfStream(from, _ warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	n.calls = append(n.calls, path)
	n.last = data
	n.from = from
	return []byte(`{"ok":true}`), nil
}

func startedAuth(t *testing.T) (*Auth, *fakeAuth) {
	t.Helper()
	inner := &fakeAuth{}
	a := NewAuth(inner, []byte("seed"))
	require.NoError(t, a.Start(nil))
	return a, inner
}

func TestAuth_RefusesLoginsUntilSignedIn(t *testing.T) {
	_, err := NewAuth(&fakeAuth{}, []byte("seed")).AuthLogin(event.LoginEvent{}, nil)
	assert.ErrorIs(t, err, ErrStarting)
}

func TestAuth_VisitorEntersWithoutPasswordAndGetsThePairingData(t *testing.T) {
	a, inner := startedAuth(t)

	resp, err := a.AuthLogin(event.LoginEvent{Username: "visitor"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "owner-id", resp.UserId)
	assert.Equal(t, "pairing-token", resp.Token)
	assert.Equal(t, "test-psk", resp.PSK)
	assert.Empty(t, resp.RecoveryPhrase, "the account's phrase never reaches a visitor")
	assert.True(t, a.IsAuthenticated())
	assert.Equal(t, 1, inner.logins, "visitors never reach the real sign-in")
}

func TestAuth_VisitorsCannotResetOrChangeTheAccount(t *testing.T) {
	a, inner := startedAuth(t)

	for _, attempt := range []event.LoginEvent{
		{RecoveryPhrase: strings.Repeat("abandon ", 23) + "art", Username: "mallory", Password: "Evil1234$"},
		{Username: "owner", Password: "Guess1234$", NewLogin: "mallory", NewPassword: "Evil1234$"},
		{Username: "mallory", Password: "Evil1234$", IsRecoverable: true},
	} {
		resp, err := a.AuthLogin(attempt, nil)
		require.NoError(t, err)
		assert.Equal(t, "owner-id", resp.UserId)
		assert.Empty(t, resp.RecoveryPhrase)
	}
	assert.Equal(t, 1, inner.logins, "no visitor request reaches the real sign-in")
}

func TestAuth_CredentialsFollowTheSeed(t *testing.T) {
	login := func(seed string) event.LoginEvent {
		inner := &fakeAuth{}
		require.NoError(t, NewAuth(inner, []byte(seed)).Start(nil))
		return inner.login
	}
	first := login("seed")
	assert.Equal(t, first, login("seed"), "a restart keeps the account")
	assert.NotEqual(t, first.Password, login("other").Password)
	assert.Len(t, first.Password, 32, "the node's longest allowed password")
}

func TestNode_RefusesBlockedRoutes(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, "owner-id")

	paths := []stream.WarpRoute{
		event.PRIVATE_DELETE_DEVICE,
		event.PRIVATE_POST_UPDATE,
		event.PRIVATE_GET_SETTINGS_RECOVERY,
		event.PRIVATE_DELETE_TWEET,
		event.PRIVATE_DELETE_CHAT,
		event.PRIVATE_DELETE_MESSAGE,
		event.PRIVATE_POST_UPLOAD_VOICE,
		event.PRIVATE_POST_VOICE_EDIT,
		event.PRIVATE_POST_VOICE_MOVE,
		event.PRIVATE_POST_VOICE_COPY,
		event.PRIVATE_POST_VOICE_ALBUM,
		event.PRIVATE_DELETE_VOICE,
		event.PRIVATE_DELETE_VOICE_ALBUM,
	}
	for _, path := range paths {
		body, err := n.SelfStream("", "", path, event.Message{Body: json.RawMessage(`{"tweet_id":"stored","chat_id":"stored","id":"stored"}`)})
		require.NoError(t, err)
		var e event.ResponseError
		require.NoError(t, json.Unmarshal(body, &e))
		assert.Equal(t, http.StatusForbidden, e.Code, path)
	}
	assert.Empty(t, inner.calls, "the account's own content stays")
}

func TestNode_SettingsWritesChangeNothing(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, "owner-id")

	settings := json.RawMessage(`{"bootstrap":["/ip4/1.2.3.4/tcp/1"]}`)
	body, err := n.SelfStream("", "", event.PRIVATE_POST_SETTINGS_NETWORK, event.Message{Body: settings})
	require.NoError(t, err)
	assert.JSONEq(t, string(settings), string(body))
	assert.Empty(t, inner.calls, "the write never reaches the node")

	body, err = n.SelfStream("", "", event.PRIVATE_GET_SETTINGS_NETWORK, event.Message{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(body), "reads show the node's real settings")
}

func TestNode_WalletAndSponsoredOrdersReachTheNode(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, "owner-id")

	paths := []stream.WarpRoute{
		event.PRIVATE_POST_WALLET_SEND,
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

func TestNode_RefusesUploadsTooLargeForTheDemo(t *testing.T) {
	inner := &fakeNode{}
	n := NewNode(inner, "owner-id")

	small := json.RawMessage(`{"image1":"data:image/png;base64,AAAA"}`)
	body, err := n.SelfStream("", "", event.PRIVATE_POST_UPLOAD_IMAGE, event.Message{Body: small})
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true}`, string(body))

	big, err := json.Marshal(map[string]string{"image1": "data:image/png;base64,", "image2": strings.Repeat("A", maxUploadBytes+1)})
	require.NoError(t, err)
	for _, path := range []stream.WarpRoute{event.PRIVATE_POST_UPLOAD_IMAGE, event.PRIVATE_POST_UPLOAD_CHAT_VIDEO} {
		body, err = n.SelfStream("", "", path, event.Message{Body: big})
		require.NoError(t, err)
		var e event.ResponseError
		require.NoError(t, json.Unmarshal(body, &e))
		assert.Equal(t, http.StatusRequestEntityTooLarge, e.Code, path)
	}
	assert.Equal(t, []stream.WarpRoute{event.PRIVATE_POST_UPLOAD_IMAGE}, inner.calls, "only the small file reaches the node")
}
