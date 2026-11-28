// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package remote

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
)

// fakeGate lets anyone in except "nobody" and answers PRIVATE_POST_PAIR itself.
type fakeGate struct{}

func (fakeGate) Login(ev event.LoginEvent, _ []byte) (json.RawMessage, error) {
	if ev.Username == "nobody" {
		return nil, errors.New("refused")
	}
	return json.RawMessage(`{"user_id":"gate"}`), nil
}

func (fakeGate) Intercept(_ []byte, req event.Message) (json.RawMessage, bool) {
	if req.Destination == event.PRIVATE_POST_PAIR {
		return json.RawMessage(`{"gate":true}`), true
	}
	return nil, false
}

func TestBridge_GateTakesOverSignInAndAnswersRequests(t *testing.T) {
	srv, auth, node := newTestBridge(t, func(b *BridgeHandler) { b.SetGate(fakeGate{}) })
	auth.AuthLogin(event.LoginEvent{Username: testUsername, Password: testPassword}, nil) //nolint:errcheck

	refused := dial(t, srv, clientKey(t))
	refused.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: "nobody"})
	assert.Equal(t, 401, responseError(t, refused.send(t, event.PRIVATE_POST_TWEET, struct{}{})).Code,
		"a login the gate refuses enrolls nothing")

	guest := dial(t, srv, clientKey(t))
	assert.JSONEq(t, `{"user_id":"gate"}`, string(guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{}).Body))
	assert.JSONEq(t, `{"gate":true}`, string(guest.send(t, event.PRIVATE_POST_PAIR, struct{}{}).Body))
	assert.Zero(t, node.callCount())

	assert.Equal(t, json.RawMessage(`{"ok":true}`), guest.send(t, event.PRIVATE_POST_TWEET, struct{}{}).Body)
	assert.Equal(t, 1, node.callCount())
	assert.Equal(t, 1, auth.logins, "the gate, not the bridge, decides sign-ins")
}
