// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package demo holds the rules of the public demo node (demo-member.go): it
// wraps the auth service and the node the remote bridge talks to.
package demo

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sync"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

// blocked are the routes visitors may not call: unpairing devices, node updates
// and wiping the shared account's content.
var blocked = map[stream.WarpRoute]struct{}{
	event.PRIVATE_DELETE_DEVICE:  {},
	event.PRIVATE_POST_UPDATE:    {},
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

// Auth signs the node in once and then lets every browser in without a
// password, pairing data included, so any visitor can pair a phone.
type Auth struct {
	authenticator

	login event.LoginEvent

	mx   sync.RWMutex
	resp *event.LoginResponse
}

// NewAuth derives the account's credentials from seed, a secret kept on disk,
// so the node keeps its identity across restarts and nobody holds a password.
func NewAuth(inner authenticator, seed []byte) *Auth {
	sum := sha256.Sum256(append([]byte("warpnet demo account "), seed...))
	return &Auth{authenticator: inner, login: event.LoginEvent{
		Username: "demo",
		Password: "Demo1!" + hex.EncodeToString(sum[:13]), // meets the password rules
	}}
}

// Start blocks until the node is signed in; run it in a goroutine once the
// node's startup loop is reading the auth handshake.
func (a *Auth) Start(psk security.PSK) error {
	resp, err := a.authenticator.AuthLogin(a.login, psk)
	if err != nil {
		return err
	}
	a.mx.Lock()
	a.resp = &resp
	a.mx.Unlock()
	return nil
}

func (a *Auth) AuthLogin(event.LoginEvent, security.PSK) (event.LoginResponse, error) {
	a.mx.RLock()
	defer a.mx.RUnlock()
	if a.resp == nil {
		return event.LoginResponse{}, ErrStarting
	}
	return *a.resp, nil
}

// Node refuses the blocked routes, turns settings writes into no-ops and keeps
// visitors' tweets, replies and profile edits in memory, showing them
// alongside the node's own; visitors may edit and delete only their tweets.
type Node struct {
	node

	ownerId string
	tweets  *guestTweets
	profile *guestProfile
}

func NewNode(inner node, ownerId string) Node {
	return Node{node: inner, ownerId: ownerId, tweets: newGuestTweets(), profile: newGuestProfile()}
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
	case event.PRIVATE_POST_USER:
		return n.editProfile(msg)
	case event.PUBLIC_GET_USER:
		return n.readUser(from, to, msg)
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

// deviceRoutes are the routes Node changes. Paired phones call the node over
// libp2p, not the bridge, so ServeDevices sends these through Node too.
func deviceRoutes() []stream.WarpRoute {
	own := []stream.WarpRoute{
		event.PRIVATE_POST_TWEET,
		event.PRIVATE_POST_SPONSORED_TWEET,
		event.PRIVATE_POST_TWEET_EDIT,
		event.PRIVATE_GET_TIMELINE,
		event.PUBLIC_GET_TWEETS,
		event.PUBLIC_GET_TWEET,
		event.PUBLIC_GET_TWEET_STATS,
		event.PRIVATE_POST_USER,
		event.PUBLIC_GET_USER,
	}
	routes := make([]stream.WarpRoute, 0, len(own)+len(blocked)+len(settingsWrites))
	routes = append(routes, own...)
	for path := range blocked {
		routes = append(routes, path)
	}
	for path := range settingsWrites {
		routes = append(routes, path)
	}
	return routes
}

type streamHost interface {
	SetStreamHandler(pid warpnet.WarpProtocolID, handler warpnet.StreamHandler)
}

type deviceList interface {
	GetNodeIDs() ([]string, error)
}

// ServeDevices takes over the node's libp2p handlers for deviceRoutes; call it
// after the node has started. Paired devices get Node's rules, other peers the
// node's own answers, so they never see visitors' tweets or profile edits.
// Either way, what reaches the node goes through its own checks, as from the
// peer that signed it.
func (n Node) ServeDevices(h streamHost, devices deviceList) {
	serve := func(s warpnet.WarpStream) { n.serveDevice(s, devices) }
	for _, path := range deviceRoutes() {
		h.SetStreamHandler(path.ProtocolID(), serve)
	}
}

func (n Node) serveDevice(s warpnet.WarpStream, devices deviceList) {
	defer func() { _ = s.Close() }()
	var (
		from, to = s.Conn().RemotePeer(), s.Conn().LocalPeer()
		path     = stream.FromPrIDToRoute(s.Protocol())
		msg      event.Message
		resp     []byte
	)
	data, err := stream.ReadRequest(s)
	if err == nil && !paired(devices, from) {
		resp, err = n.node.SelfStream(from, to, path, data)
		data = nil
	}
	if data != nil {
		if err = json.Unmarshal(data, &msg); err == nil {
			resp, err = n.SelfStream(from, to, path, msg)
		}
	}
	if err != nil {
		resp, _ = json.Marshal(event.ResponseError{Message: err.Error()})
	}
	_, _ = s.Write(resp)
}

func (n Node) editProfile(msg event.Message) ([]byte, error) {
	var ev domain.User
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return nil, err
	}
	var sent struct {
		Bio *string `json:"bio"`
	}
	if json.Unmarshal(msg.Body, &sent) == nil && sent.Bio != nil && *sent.Bio == "" {
		ev.IsBioCleared = true
	}
	u := n.profile.set(ev)
	u.Id = n.ownerId
	return json.Marshal(u)
}

func (n Node) readUser(from, to warpnet.WarpPeerID, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, event.PUBLIC_GET_USER, msg)
	var u domain.User
	if err != nil || json.Unmarshal(bt, &u) != nil || u.Id != n.ownerId {
		return bt, err
	}
	return json.Marshal(n.profile.apply(u))
}

func paired(devices deviceList, peer warpnet.WarpPeerID) bool {
	ids, err := devices.GetNodeIDs()
	return err == nil && slices.Contains(ids, peer.String())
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
