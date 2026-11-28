// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"testing"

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

var (
	guestKey = []byte("guest-browser-key")
	otherKey = []byte("other-browser-key")
	ownerKey = []byte("owner-browser-key")
)

type fakeAuth struct{ logins int }

func (f *fakeAuth) AuthLogin(ev event.LoginEvent, _ security.PSK) (event.LoginResponse, error) {
	f.logins++
	return event.LoginResponse{UserId: "owner-id", Token: "pairing-token", PSK: "test-psk"}, nil
}

func (f *fakeAuth) PrivateKey() ed25519.PrivateKey { return nil }
func (f *fakeAuth) IsAuthenticated() bool          { return f.logins > 0 }

func newDemo(t *testing.T) (*Demo, *fakeAuth) {
	t.Helper()
	t.Setenv("DEMO_USERNAME", testUsername)
	t.Setenv("DEMO_PASSWORD", testPassword)
	d := NewFromEnv()
	require.NotNil(t, d)
	auth := &fakeAuth{}
	d.Start(auth, security.PSK("test-psk"))
	return d, auth
}

func login(t *testing.T, d *Demo, key []byte, ev event.LoginEvent) event.LoginResponse {
	t.Helper()
	bt, err := d.Login(ev, key)
	require.NoError(t, err)
	var r event.LoginResponse
	require.NoError(t, json.Unmarshal(bt, &r))
	return r
}

func msg(path string, body string) event.Message {
	return event.Message{Destination: path, Body: json.RawMessage(body)}
}

func TestDemo_OffWithoutCredentials(t *testing.T) {
	t.Setenv("DEMO_USERNAME", "")
	t.Setenv("DEMO_PASSWORD", "")
	assert.Nil(t, NewFromEnv())
}

func TestDemo_RefusesLoginsUntilSignedIn(t *testing.T) {
	t.Setenv("DEMO_USERNAME", testUsername)
	t.Setenv("DEMO_PASSWORD", testPassword)
	_, err := NewFromEnv().Login(event.LoginEvent{}, guestKey)
	assert.Error(t, err)
}

func TestDemo_GuestEntersWithoutPasswordButGetsNoPairingSecrets(t *testing.T) {
	d, auth := newDemo(t)

	resp := login(t, d, guestKey, event.LoginEvent{Username: "x", Password: "y"})
	assert.Equal(t, "owner-id", resp.UserId)
	assert.Empty(t, resp.Token)
	assert.Empty(t, resp.PSK)
	assert.Equal(t, 1, auth.logins, "guests never reach the real sign-in")

	_, intercepted := d.Intercept(guestKey, msg(event.PRIVATE_POST_TWEET, `{}`))
	assert.False(t, intercepted)
}

func TestDemo_GuestIsRefusedBlockedRoutes(t *testing.T) {
	d, _ := newDemo(t)
	login(t, d, guestKey, event.LoginEvent{})

	for path := range demoBlocked {
		body, ok := d.Intercept(guestKey, msg(path, `{}`))
		require.True(t, ok, path)
		var e event.ResponseError
		require.NoError(t, json.Unmarshal(body, &e))
		assert.Equal(t, http.StatusForbidden, e.Code, path)
	}
}

func TestDemo_GuestUsesTheWalletAndSponsoredTweets(t *testing.T) {
	d, _ := newDemo(t)
	login(t, d, guestKey, event.LoginEvent{})

	for _, path := range []string{
		event.PRIVATE_POST_WALLET_SEND,
		event.PRIVATE_POST_SPONSORED_TWEET,
		event.PRIVATE_GET_SPONSORED_QUOTE,
		event.PRIVATE_POST_SPONSORED_ORDER,
	} {
		_, intercepted := d.Intercept(guestKey, msg(path, `{}`))
		assert.False(t, intercepted, path)
	}
}

func TestDemo_GuestSettingsStayWithTheGuest(t *testing.T) {
	d, _ := newDemo(t)
	login(t, d, guestKey, event.LoginEvent{})
	login(t, d, otherKey, event.LoginEvent{})

	settings := `{"bootstrap":["/ip4/1.2.3.4/tcp/1"]}`
	saved, ok := d.Intercept(guestKey, msg(event.PRIVATE_POST_SETTINGS_NETWORK, settings))
	assert.True(t, ok, "the write never reaches the node")
	assert.JSONEq(t, settings, string(saved))

	read, ok := d.Intercept(guestKey, msg(event.PRIVATE_GET_SETTINGS_NETWORK, `{}`))
	assert.True(t, ok)
	assert.JSONEq(t, settings, string(read))

	_, ok = d.Intercept(otherKey, msg(event.PRIVATE_GET_SETTINGS_NETWORK, `{}`))
	assert.False(t, ok, "other browsers read the node's real settings")

	login(t, d, guestKey, event.LoginEvent{})
	_, ok = d.Intercept(guestKey, msg(event.PRIVATE_GET_SETTINGS_NETWORK, `{}`))
	assert.False(t, ok, "a new sign-in starts from the node's settings")
}

func TestDemo_OwnerKeepsFullAccess(t *testing.T) {
	d, _ := newDemo(t)

	resp := login(t, d, ownerKey, event.LoginEvent{Username: testUsername, Password: testPassword})
	assert.Equal(t, "pairing-token", resp.Token)
	assert.Equal(t, "test-psk", resp.PSK)

	for _, path := range []string{event.PRIVATE_POST_PAIR, event.PRIVATE_POST_SETTINGS_NETWORK} {
		_, intercepted := d.Intercept(ownerKey, msg(path, `{}`))
		assert.False(t, intercepted, path)
	}

	login(t, d, ownerKey, event.LoginEvent{})
	_, intercepted := d.Intercept(ownerKey, msg(event.PRIVATE_POST_PAIR, `{}`))
	assert.True(t, intercepted, "a guest login on the owner's browser drops the owner rights")
}

func TestDemo_ProbeSaysDemo(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeIsDemo(rec, httptest.NewRequest(http.MethodGet, PathIsDemo, nil))
	assert.Equal(t, "true", rec.Body.String())
}
