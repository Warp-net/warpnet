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
	"github.com/Warp-net/warpnet/domain"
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

// Node refuses the blocked routes, turns settings writes into no-ops and keeps
// the dashboard's tweets and replies in guestTweets, showing them alongside
// the node's own; guests may edit and delete only those.
type Node struct {
	node

	tweets *guestTweets
}

func NewNode(inner node) Node {
	return Node{node: inner, tweets: newGuestTweets()}
}

func (n Node) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	if msg, ok := data.(event.Message); ok && path == event.PRIVATE_DELETE_TWEET {
		return n.deleteTweet(msg)
	}
	if _, ok := blocked[path]; ok {
		return forbidden()
	}
	msg, ok := data.(event.Message)
	if !ok {
		return n.node.SelfStream(from, to, path, data)
	}
	if _, ok := settingsWrites[path]; ok {
		return msg.Body, nil
	}
	switch path {
	case event.PRIVATE_POST_TWEET, event.PRIVATE_POST_SPONSORED_TWEET:
		return n.postTweet(msg)
	case event.PRIVATE_POST_TWEET_EDIT:
		return n.editTweet(msg)
	case event.PRIVATE_GET_TIMELINE, event.PUBLIC_GET_TWEETS:
		return n.readTweets(from, to, path, msg)
	case event.PUBLIC_GET_TWEET:
		var ev event.GetTweetEvent
		if json.Unmarshal(msg.Body, &ev) == nil {
			if t, ok := n.tweets.get(ev.TweetId); ok {
				return json.Marshal(t)
			}
		}
	case event.PUBLIC_GET_TWEET_STATS:
		return n.tweetStats(from, to, msg)
	}
	return n.node.SelfStream(from, to, path, msg)
}

func (n Node) postTweet(msg event.Message) ([]byte, error) {
	var t domain.Tweet
	if err := json.Unmarshal(msg.Body, &t); err != nil {
		return nil, err
	}
	if t.UserId == "" || (t.Text == "" && !t.IsSponsored()) || len(t.Text) > tweetBytesLimit {
		return json.Marshal(event.ResponseError{Code: http.StatusBadRequest, Message: "empty or too long tweet"})
	}
	return json.Marshal(n.tweets.add(t))
}

// editTweet edits a guest's tweet; the node's stored tweets stay as they are.
func (n Node) editTweet(msg event.Message) ([]byte, error) {
	var ev event.EditTweetEvent
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return nil, err
	}
	if ev.Text == "" || len(ev.Text) > tweetBytesLimit {
		return json.Marshal(event.ResponseError{Code: http.StatusBadRequest, Message: "empty or too long tweet"})
	}
	if t, ok := n.tweets.edit(ev.TweetId, ev.Text); ok {
		return json.Marshal(t)
	}
	return forbidden()
}

// deleteTweet deletes a guest's tweet; the node's stored tweets stay.
func (n Node) deleteTweet(msg event.Message) ([]byte, error) {
	var ev event.DeleteTweetEvent
	if json.Unmarshal(msg.Body, &ev) == nil && n.tweets.remove(ev.TweetId) {
		return []byte(event.Accepted), nil
	}
	return forbidden()
}

// readTweets puts the guests' tweets on top of the first page of the timeline,
// a profile, or a thread's replies.
func (n Node) readTweets(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, path, msg)
	var ev event.GetAllTweetsEvent
	if json.Unmarshal(msg.Body, &ev) != nil || (ev.Cursor != nil && *ev.Cursor != "") {
		return bt, err
	}
	var own []domain.Tweet
	switch {
	case ev.RootId != "" || ev.ParentId != "":
		parent := ev.ParentId
		if parent == "" {
			parent = ev.RootId
		}
		own = n.tweets.replies(parent)
	case path == event.PRIVATE_GET_TIMELINE:
		own = n.tweets.roots("")
	default:
		own = n.tweets.roots(ev.UserId)
	}
	if len(own) == 0 {
		return bt, err
	}
	var resp event.TweetsResponse
	if err != nil || json.Unmarshal(bt, &resp) != nil {
		resp = event.TweetsResponse{UserId: ev.UserId}
	}
	resp.Tweets = append(own, resp.Tweets...)
	return json.Marshal(resp)
}

// tweetStats counts the guests' replies in; a guest's own tweet has no stats
// on the node.
func (n Node) tweetStats(from, to warpnet.WarpPeerID, msg event.Message) ([]byte, error) {
	var ev event.GetTweetStatsEvent
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return n.node.SelfStream(from, to, event.PUBLIC_GET_TWEET_STATS, msg)
	}
	replies := uint64(len(n.tweets.replies(ev.TweetId)))
	if _, own := n.tweets.get(ev.TweetId); own {
		return json.Marshal(event.TweetStatsResponse{TweetId: ev.TweetId, RepliesCount: replies})
	}
	bt, err := n.node.SelfStream(from, to, event.PUBLIC_GET_TWEET_STATS, msg)
	var stats event.TweetStatsResponse
	if err != nil || replies == 0 || json.Unmarshal(bt, &stats) != nil || stats.TweetId == "" {
		return bt, err
	}
	stats.RepliesCount += replies
	return json.Marshal(stats)
}

func forbidden() ([]byte, error) {
	return json.Marshal(event.ResponseError{Code: http.StatusForbidden, Message: "not available on the demo node"})
}

// PathIsDemo is the public probe the dashboard uses to show "Enter the demo".
const PathIsDemo = "/is-demo"

func ServeIsDemo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("true"))
}
