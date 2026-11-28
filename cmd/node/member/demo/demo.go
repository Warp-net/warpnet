// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package demo is the public demo node: the remote node (remote-member.go) built
// with demo-member.go and -tags demo. To remove it: delete this package,
// demo-member.go, Dockerfile.demo and every line tagged "demo mode".
package demo

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"os"
	"sync"

	"github.com/Warp-net/warpnet/cmd/node/member/remote"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	log "github.com/sirupsen/logrus"
)

// demoBlocked are the routes a guest may not call: pairing, node updates and
// wiping the shared account's content.
var demoBlocked = map[string]struct{}{
	event.PRIVATE_POST_PAIR:      {},
	event.PRIVATE_DELETE_DEVICE:  {},
	event.PRIVATE_POST_UPDATE:    {},
	event.PRIVATE_POST_USER:      {},
	event.PRIVATE_DELETE_TWEET:   {},
	event.PRIVATE_DELETE_CHAT:    {},
	event.PRIVATE_DELETE_MESSAGE: {},
}

// demoSettings maps each settings write to the read that shows it back. A guest's
// write never reaches the node: it is kept for that browser alone and echoed.
var demoSettings = map[string]string{
	event.PRIVATE_POST_SETTINGS_NOTIFICATION: event.PRIVATE_GET_SETTINGS_NOTIFICATION,
	event.PRIVATE_POST_SETTINGS_GATEWAY:      event.PRIVATE_GET_SETTINGS_GATEWAY,
	event.PRIVATE_POST_SETTINGS_RATELIMIT:    event.PRIVATE_GET_SETTINGS_RATELIMIT,
	event.PRIVATE_POST_SETTINGS_SPONSORED:    event.PRIVATE_GET_SETTINGS_SPONSORED,
	event.PRIVATE_POST_SETTINGS_NETWORK:      event.PRIVATE_GET_SETTINGS_NETWORK,
	event.PRIVATE_POST_SETTINGS_WALLET:       event.PRIVATE_GET_SETTINGS_WALLET,
}

// maxDemoGuests caps the per-browser settings kept in memory.
const maxDemoGuests = 1000

// Demo signs the node in once at startup with the owner's credentials and then
// lets any browser in as a guest without a password. A login with the owner's
// credentials gets the full session (pairing QR, every route); a guest gets the
// session without token and PSK, is refused the demoBlocked routes, and its
// settings writes stay with its own browser (demoSettings).
type Demo struct {
	username, password string

	mx       sync.RWMutex
	resp     *event.LoginResponse
	owners   map[string]struct{}
	settings map[string]map[string]json.RawMessage // browser key -> read path -> body
}

// NewFromEnv returns nil unless DEMO_USERNAME and DEMO_PASSWORD are set.
func NewFromEnv() *Demo {
	username, password := os.Getenv("DEMO_USERNAME"), os.Getenv("DEMO_PASSWORD")
	if username == "" || password == "" {
		return nil
	}
	return &Demo{
		username: username,
		password: password,
		owners:   make(map[string]struct{}),
		settings: make(map[string]map[string]json.RawMessage),
	}
}

// Start blocks until the node is signed in; run it in a goroutine once the
// node's startup loop is reading the auth handshake.
func (d *Demo) Start(auth remote.Authenticator, psk security.PSK) {
	resp, err := auth.AuthLogin(event.LoginEvent{Username: d.username, Password: d.password}, psk)
	if err != nil {
		log.Errorf("demo: sign-in: %v", err)
		return
	}
	d.mx.Lock()
	d.resp = &resp
	d.mx.Unlock()
	log.Infoln("demo: on, guests need no password")
}

// Login implements remote.Gate.
func (d *Demo) Login(ev event.LoginEvent, static []byte) (json.RawMessage, error) {
	d.mx.Lock()
	defer d.mx.Unlock()
	if d.resp == nil {
		return nil, errors.New("demo node is still starting, try again in a minute")
	}
	resp := *d.resp
	delete(d.settings, string(static))
	if d.isOwnerCredentials(ev) {
		d.owners[string(static)] = struct{}{}
	} else {
		delete(d.owners, string(static))
		resp.Token, resp.PSK = "", ""
	}
	return json.Marshal(resp)
}

func (d *Demo) isOwnerCredentials(ev event.LoginEvent) bool {
	user := subtle.ConstantTimeCompare([]byte(ev.Username), []byte(d.username))
	pass := subtle.ConstantTimeCompare([]byte(ev.Password), []byte(d.password))
	return user&pass == 1
}

// Intercept implements remote.Gate: it answers a guest's request itself when
// it must not reach the node.
func (d *Demo) Intercept(static []byte, req event.Message) (json.RawMessage, bool) {
	d.mx.Lock()
	defer d.mx.Unlock()
	key := string(static)
	if _, isOwner := d.owners[key]; isOwner {
		return nil, false
	}
	if _, ok := demoBlocked[req.Destination]; ok {
		return newDemoForbiddenResp(), true
	}
	if read, ok := demoSettings[req.Destination]; ok {
		if d.settings[key] == nil {
			if len(d.settings) >= maxDemoGuests {
				d.settings = make(map[string]map[string]json.RawMessage)
			}
			d.settings[key] = make(map[string]json.RawMessage)
		}
		d.settings[key][read] = req.Body
		return req.Body, true
	}
	if body, ok := d.settings[key][req.Destination]; ok {
		return body, true
	}
	return nil, false
}

func newDemoForbiddenResp() json.RawMessage {
	bt, _ := json.Marshal(event.ResponseError{
		Code:    http.StatusForbidden,
		Message: "not available on the demo node",
	})
	return bt
}

// PathIsDemo is the public probe the dashboard uses to show "Enter the demo".
const PathIsDemo = "/is-demo"

func ServeIsDemo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("true"))
}
