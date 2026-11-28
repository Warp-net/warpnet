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

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

// blocked are the routes the dashboard may not call: pairing, node updates and
// wiping the shared account's content.
var blocked = map[stream.WarpRoute]struct{}{
	event.PRIVATE_POST_PAIR:      {},
	event.PRIVATE_DELETE_DEVICE:  {},
	event.PRIVATE_POST_UPDATE:    {},
	event.PRIVATE_POST_USER:      {},
	event.PRIVATE_DELETE_TWEET:   {},
	event.PRIVATE_DELETE_CHAT:    {},
	event.PRIVATE_DELETE_MESSAGE: {},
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

// Node refuses the blocked routes and turns settings writes into no-ops.
type Node struct {
	node
}

func NewNode(inner node) Node { return Node{node: inner} }

func (n Node) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	if _, ok := blocked[path]; ok {
		return json.Marshal(event.ResponseError{Code: http.StatusForbidden, Message: "not available on the demo node"})
	}
	if _, ok := settingsWrites[path]; ok {
		if msg, ok := data.(event.Message); ok {
			return msg.Body, nil
		}
	}
	return n.node.SelfStream(from, to, path, data)
}

// PathIsDemo is the public probe the dashboard uses to show "Enter the demo".
const PathIsDemo = "/is-demo"

func ServeIsDemo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("true"))
}
