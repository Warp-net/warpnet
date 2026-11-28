// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package demo holds the rules of the public demo node (demo-member.go): it
// wraps the auth service and the node the remote bridge talks to.
package demo

import (
	"crypto/ed25519"
	"crypto/subtle"
	"errors"
	"net/http"
	"sync"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

// blocked are the routes the dashboard may not call: pairing, node updates,
// wiping the shared account's content, and media uploads, so anonymous guests
// can't put images or videos (CSAM above all) on this node and its followers.
var blocked = map[stream.WarpRoute]struct{}{
	event.PRIVATE_POST_PAIR:              {},
	event.PRIVATE_DELETE_DEVICE:          {},
	event.PRIVATE_POST_UPDATE:            {},
	event.PRIVATE_POST_USER:              {},
	event.PRIVATE_DELETE_TWEET:           {},
	event.PRIVATE_DELETE_CHAT:            {},
	event.PRIVATE_DELETE_MESSAGE:         {},
	event.PRIVATE_POST_UPLOAD_IMAGE:      {},
	event.PRIVATE_POST_UPLOAD_VIDEO:      {},
	event.PRIVATE_POST_UPLOAD_CHAT_IMAGE: {},
	event.PRIVATE_POST_UPLOAD_CHAT_VIDEO: {},
}

// settingsWrites are answered with the submitted settings and never stored.
var settingsWrites = map[stream.WarpRoute]struct{}{
	event.PRIVATE_POST_SETTINGS_NOTIFICATION: {},
	event.PRIVATE_POST_SETTINGS_GATEWAY:      {},
	event.PRIVATE_POST_SETTINGS_RATELIMIT:    {},
	event.PRIVATE_POST_SETTINGS_SPONSORED:    {},
	event.PRIVATE_POST_SETTINGS_NETWORK:      {},
	event.PRIVATE_POST_SETTINGS_WALLET:       {},
}

type authenticator interface {
	AuthLogin(message event.LoginEvent, psk security.PSK) (event.LoginResponse, error)
	PrivateKey() ed25519.PrivateKey
	IsAuthenticated() bool
}

type node interface {
	SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error)
}

// ErrStarting is returned to browsers until the node has signed in.
var ErrStarting = errors.New("demo node is still starting, try again in a minute")

// Auth signs the node in once with the owner's credentials and then lets every
// browser in without a password. Only the owner's credentials get the pairing
// token and PSK (the QR code for App Review).
type Auth struct {
	authenticator

	username, password string

	mx   sync.RWMutex
	resp *event.LoginResponse
}

func NewAuth(inner authenticator, username, password string) *Auth {
	return &Auth{authenticator: inner, username: username, password: password}
}

// Start blocks until the node is signed in; run it in a goroutine once the
// node's startup loop is reading the auth handshake.
func (a *Auth) Start(psk security.PSK) error {
	resp, err := a.authenticator.AuthLogin(event.LoginEvent{Username: a.username, Password: a.password}, psk)
	if err != nil {
		return err
	}
	a.mx.Lock()
	a.resp = &resp
	a.mx.Unlock()
	return nil
}

func (a *Auth) AuthLogin(ev event.LoginEvent, _ security.PSK) (event.LoginResponse, error) {
	a.mx.RLock()
	defer a.mx.RUnlock()
	if a.resp == nil {
		return event.LoginResponse{}, ErrStarting
	}
	resp := *a.resp
	user := subtle.ConstantTimeCompare([]byte(ev.Username), []byte(a.username))
	pass := subtle.ConstantTimeCompare([]byte(ev.Password), []byte(a.password))
	if user&pass != 1 {
		resp.Token, resp.PSK = "", ""
	}
	return resp, nil
}

// Node refuses the blocked routes, turns settings writes into no-ops and keeps
// replies to other networks' posts on this node.
type Node struct {
	node

	key func() ed25519.PrivateKey // re-signs a request whose body was changed
}

func NewNode(inner node, key func() ed25519.PrivateKey) Node {
	return Node{node: inner, key: key}
}

func (n Node) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	if _, ok := blocked[path]; ok {
		return json.Marshal(event.ResponseError{Code: http.StatusForbidden, Message: "not available on the demo node"})
	}
	msg, isMsg := data.(event.Message)
	if _, ok := settingsWrites[path]; ok && isMsg {
		return msg.Body, nil
	}
	if path == event.PRIVATE_POST_TWEET && isMsg {
		// A reply to another network's user loses parent_user_id: the node
		// stores it in the thread but has no author to forward it to, so it
		// never reaches the bridge gateway.
		if local, ok := n.withoutBridgedField(msg, "parent_user_id"); ok {
			data = local
		}
	}
	if path == event.PUBLIC_GET_TWEETS && isMsg {
		if local, ok := n.withoutBridgedField(msg, "root_user_id"); ok {
			return n.threadWithLocalReplies(from, to, msg, local)
		}
	}
	return n.node.SelfStream(from, to, path, data)
}

// threadWithLocalReplies serves a thread rooted in another network: the node
// asks the gateway for it, which never saw the replies kept here, so the first
// page also gets this node's own replies (the same request without
// root_user_id reads the local index).
func (n Node) threadWithLocalReplies(from, to warpnet.WarpPeerID, msg, local event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, event.PUBLIC_GET_TWEETS, msg)
	var ev event.GetAllTweetsEvent
	if json.Unmarshal(msg.Body, &ev) != nil || (ev.Cursor != nil && *ev.Cursor != "") {
		return bt, err
	}
	var remote event.TweetsResponse
	if err != nil || json.Unmarshal(bt, &remote) != nil {
		remote = event.TweetsResponse{}
	}
	localBt, localErr := n.node.SelfStream(from, to, event.PUBLIC_GET_TWEETS, local)
	var own event.TweetsResponse
	if localErr != nil || json.Unmarshal(localBt, &own) != nil || len(own.Tweets) == 0 {
		return bt, err
	}
	seen := make(map[string]struct{}, len(remote.Tweets))
	for _, t := range remote.Tweets {
		seen[t.Id] = struct{}{}
	}
	merged := make([]domain.Tweet, 0, len(own.Tweets)+len(remote.Tweets))
	for _, t := range own.Tweets {
		if _, dup := seen[t.Id]; !dup {
			merged = append(merged, t)
		}
	}
	remote.Tweets = append(merged, remote.Tweets...)
	if remote.UserId == "" {
		remote.UserId = own.UserId
	}
	return json.Marshal(remote)
}

// withoutBridgedField returns msg without the user-id field when it names
// another network's user, signed again since the body changed.
func (n Node) withoutBridgedField(msg event.Message, field string) (event.Message, bool) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(msg.Body, &body); err != nil {
		return msg, false
	}
	var userId string
	if err := json.Unmarshal(body[field], &userId); err != nil || !bridge.IsBridgedUserID(userId) {
		return msg, false
	}
	delete(body, field)
	bt, err := json.Marshal(body)
	if err != nil {
		return msg, false
	}
	msg.Body = bt
	msg.Signature = security.Sign(n.key(), msg.SigningBytes())
	return msg, true
}

// PathIsDemo is the public probe the dashboard uses to show "Enter the demo".
const PathIsDemo = "/is-demo"

func ServeIsDemo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("true"))
}
