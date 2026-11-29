// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/member/remote"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type keyedAuth struct {
	fakeAuth

	priv ed25519.PrivateKey
}

func (k *keyedAuth) PrivateKey() ed25519.PrivateKey { return k.priv }

type wsClient struct {
	conn    *websocket.Conn
	session *security.NoiseSession
}

func (c *wsClient) send(t *testing.T, path string, body any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := json.Marshal(event.Message{MessageId: "id", Destination: path, Body: raw, Timestamp: time.Now()})
	require.NoError(t, err)
	sealed, err := c.session.Encrypt(req)
	require.NoError(t, err)
	require.NoError(t, c.conn.WriteMessage(websocket.BinaryMessage, sealed))
	_, frame, err := c.conn.ReadMessage()
	require.NoError(t, err)
	plain, err := c.session.Decrypt(frame)
	require.NoError(t, err)
	var resp event.Message
	require.NoError(t, json.Unmarshal(plain, &resp))
	return resp.Body
}

// TestDemo_GuestThroughTheRemoteBridge runs the wrappers behind the unchanged
// remote bridge, the way demo-member.go wires them.
func TestDemo_GuestThroughTheRemoteBridge(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	a := NewAuth(&keyedAuth{priv: priv}, []byte("seed"))
	require.NoError(t, a.Start(nil))
	node := &fakeNode{}

	serverKey, err := security.GenerateNoiseKey()
	require.NoError(t, err)
	bridge := remote.NewBridgeHandler(
		func(read func() ([]byte, error), write func([]byte) error) (remote.Channel, error) {
			return security.NoiseHandshake(serverKey, read, write)
		},
		a, security.PSK("test-psk"), func() bool { return false },
	)
	bridge.AttachNode(NewNode(node, "owner-id"))
	srv := httptest.NewServer(bridge.Handle())
	t.Cleanup(srv.Close)

	dial := func() *wsClient {
		conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), http.Header{})
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		t.Cleanup(func() { _ = conn.Close() })
		key, err := security.GenerateNoiseKey()
		require.NoError(t, err)
		session, err := security.NoiseHandshakeInitiator(key,
			func() ([]byte, error) { _, f, err := conn.ReadMessage(); return f, err },
			func(m []byte) error { return conn.WriteMessage(websocket.BinaryMessage, m) },
		)
		require.NoError(t, err)
		return &wsClient{conn: conn, session: session}
	}
	guest, other := dial(), dial()

	var login event.LoginResponse
	require.NoError(t, json.Unmarshal(guest.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: "guest"}), &login))
	assert.Equal(t, "owner-id", login.UserId)
	assert.Equal(t, "pairing-token", login.Token)
	other.send(t, event.PRIVATE_POST_LOGIN, event.LoginEvent{Username: "guest"})

	var refused event.ResponseError
	require.NoError(t, json.Unmarshal(guest.send(t, event.PRIVATE_DELETE_TWEET, struct{}{}), &refused))
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.JSONEq(t, `{"ok":true}`, string(guest.send(t, event.PRIVATE_GET_CHATS, struct{}{})))

	guest.send(t, event.PRIVATE_POST_LOGOUT, struct{}{})
	assert.JSONEq(t, `{"ok":true}`, string(other.send(t, event.PRIVATE_GET_CHATS, struct{}{})),
		"a guest's logout leaves other browsers signed in")
	assert.Len(t, node.calls, 2)
}
