// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package remote

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newDemoBridge(t *testing.T) (*httptest.Server, *fakeAuth, *fakeNode) {
	t.Helper()
	t.Setenv("DEMO_USERNAME", testUsername)
	t.Setenv("DEMO_PASSWORD", testPassword)

	auth := newFakeAuth(t)
	node := &fakeNode{}
	demo := NewDemoFromEnv()
	require.NotNil(t, demo)
	demo.Start(auth, security.PSK("test-psk"))

	handler := NewBridgeHandler(
		func(read func() ([]byte, error), write func([]byte) error) (Channel, error) {
			key, err := security.GenerateNoiseKey()
			if err != nil {
				return nil, err
			}
			return security.NoiseHandshake(key, read, write)
		},
		auth,
		security.PSK("test-psk"),
		func() bool { return false },
	)
	handler.EnableDemo(demo)
	handler.AttachNode(node)

	srv := httptest.NewServer(handler.Handle())
	t.Cleanup(srv.Close)
	return srv, auth, node
}

func loginResponse(t *testing.T, resp event.Message) event.LoginResponse {
	t.Helper()
	var r event.LoginResponse
	require.NoError(t, json.Unmarshal(resp.Body, &r))
	return r
}

func TestDemo_OffWithoutCredentials(t *testing.T) {
	t.Setenv("DEMO_USERNAME", "")
	t.Setenv("DEMO_PASSWORD", "")
	assert.Nil(t, NewDemoFromEnv())

	srv, _, _ := newTestBridge(t)
	resp := dial(t, srv, clientKey(t)).send(t, pathIsDemo, struct{}{})
	assert.Equal(t, json.RawMessage(`false`), resp.Body)
}

func TestDemo_GuestEntersWithoutPasswordButGetsNoPairingSecrets(t *testing.T) {
	srv, auth, node := newDemoBridge(t)
	guest := dial(t, srv, clientKey(t))

	assert.Equal(t, json.RawMessage(`true`), guest.send(t, pathIsDemo, struct{}{}).Body)

	resp := loginResponse(t, guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: "x", Password: "y"}))
	assert.Equal(t, "owner-id", resp.UserId)
	assert.Empty(t, resp.Token)
	assert.Empty(t, resp.PSK)

	assert.Equal(t, json.RawMessage(`{"ok":true}`), guest.send(t, event.PRIVATE_POST_TWEET, struct{}{}).Body)
	assert.Equal(t, 1, auth.logins, "guests never reach the real sign-in")
	assert.Equal(t, 1, node.callCount())
}

func TestDemo_GuestIsRefusedBlockedRoutes(t *testing.T) {
	srv, _, node := newDemoBridge(t)
	guest := dial(t, srv, clientKey(t))
	guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})

	for path := range demoBlocked {
		assert.Equal(t, http.StatusForbidden, responseError(t, guest.send(t, path, struct{}{})).Code, path)
	}
	assert.Zero(t, node.callCount())
}

func TestDemo_GuestUsesTheWalletAndSponsoredTweets(t *testing.T) {
	srv, _, node := newDemoBridge(t)
	guest := dial(t, srv, clientKey(t))
	guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})

	for _, path := range []string{
		event.PRIVATE_POST_WALLET_SEND,
		event.PRIVATE_POST_SPONSORED_TWEET,
		event.PRIVATE_GET_SPONSORED_QUOTE,
		event.PRIVATE_POST_SPONSORED_ORDER,
	} {
		assert.Equal(t, json.RawMessage(`{"ok":true}`), guest.send(t, path, struct{}{}).Body, path)
	}
	assert.Equal(t, 4, node.callCount())
}

func TestDemo_GuestSettingsStayWithTheGuest(t *testing.T) {
	srv, _, node := newDemoBridge(t)
	guest := dial(t, srv, clientKey(t))
	other := dial(t, srv, clientKey(t))
	guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})
	other.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})

	settings := map[string]any{"bootstrap": []string{"/ip4/1.2.3.4/tcp/1"}}
	saved := guest.send(t, event.PRIVATE_POST_SETTINGS_NETWORK, settings)
	assert.JSONEq(t, `{"bootstrap":["/ip4/1.2.3.4/tcp/1"]}`, string(saved.Body))
	assert.Zero(t, node.callCount(), "the write never reaches the node")

	read := guest.send(t, event.PRIVATE_GET_SETTINGS_NETWORK, struct{}{})
	assert.JSONEq(t, `{"bootstrap":["/ip4/1.2.3.4/tcp/1"]}`, string(read.Body))
	assert.Zero(t, node.callCount())

	assert.Equal(t, json.RawMessage(`{"ok":true}`), other.send(t, event.PRIVATE_GET_SETTINGS_NETWORK, struct{}{}).Body)
	assert.Equal(t, 1, node.callCount(), "other browsers read the node's real settings")
}

func TestDemo_OwnerKeepsFullAccess(t *testing.T) {
	srv, _, node := newDemoBridge(t)
	owner := dial(t, srv, clientKey(t))

	resp := loginResponse(t, owner.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: testUsername, Password: testPassword}))
	assert.Equal(t, "pairing-token", resp.Token)

	assert.Equal(t, json.RawMessage(`{"ok":true}`), owner.send(t, event.PRIVATE_POST_SETTINGS_NETWORK, struct{}{}).Body)
	assert.Equal(t, 1, node.callCount())
}

func TestDemo_GuestLogoutLeavesTheNodeSignedIn(t *testing.T) {
	srv, auth, _ := newDemoBridge(t)
	guest := dial(t, srv, clientKey(t))
	other := dial(t, srv, clientKey(t))
	guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})
	other.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})

	guest.send(t, event.PRIVATE_POST_LOGOUT, struct{}{})

	assert.True(t, auth.IsAuthenticated())
	assert.Equal(t, json.RawMessage(`{"ok":true}`), other.send(t, event.PRIVATE_POST_TWEET, struct{}{}).Body)
	guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{})
	assert.Equal(t, json.RawMessage(`{"ok":true}`), guest.send(t, event.PRIVATE_POST_TWEET, struct{}{}).Body)
}
