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
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
)

// route answers a request from the dashboard or a paired device in place of
// the node.
type route func(n Node, from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error)

// routes are the requests Node answers itself or changes; the rest reach the
// node as they are.
var routes = map[stream.WarpRoute]route{
	event.PRIVATE_DELETE_DEVICE:         Node.refuse,
	event.PRIVATE_POST_UPDATE:           Node.refuse,
	event.PRIVATE_GET_SETTINGS_RECOVERY: Node.refuse,
	event.PRIVATE_POST_UPLOAD_VOICE:     Node.refuse,
	event.PRIVATE_POST_VOICE_EDIT:       Node.refuse,
	event.PRIVATE_POST_VOICE_MOVE:       Node.refuse,
	event.PRIVATE_POST_VOICE_COPY:       Node.refuse,
	event.PRIVATE_POST_VOICE_ALBUM:      Node.refuse,
	event.PRIVATE_DELETE_VOICE:          Node.refuse,
	event.PRIVATE_DELETE_VOICE_ALBUM:    Node.refuse,

	// settings writes are answered with what was sent and never stored
	event.PRIVATE_POST_SETTINGS_NOTIFICATION: Node.echo,
	event.PRIVATE_POST_SETTINGS_GATEWAY:      Node.echo,
	event.PRIVATE_POST_SETTINGS_RATELIMIT:    Node.echo,
	event.PRIVATE_POST_SETTINGS_SPONSORED:    Node.echo,
	event.PRIVATE_POST_SETTINGS_NETWORK:      Node.echo,
	event.PRIVATE_POST_SETTINGS_WALLET:       Node.echo,

	event.PRIVATE_POST_TWEET:           Node.postTweet,
	event.PRIVATE_POST_SPONSORED_TWEET: Node.postTweet,
	event.PRIVATE_POST_TWEET_EDIT:      Node.editTweet,
	event.PRIVATE_DELETE_TWEET:         Node.deleteTweet,
	event.PRIVATE_GET_TIMELINE:         Node.readTweets,
	event.PUBLIC_GET_TWEETS:            Node.readTweets,
	event.PUBLIC_GET_TWEET:             Node.readTweet,
	event.PUBLIC_GET_TWEET_STATS:       Node.tweetStats,

	event.PUBLIC_POST_CHAT:       Node.postChat,
	event.PUBLIC_POST_MESSAGE:    Node.postMessage,
	event.PRIVATE_GET_CHATS:      Node.readChats,
	event.PRIVATE_GET_CHAT:       Node.readChat,
	event.PRIVATE_GET_MESSAGES:   Node.readMessages,
	event.PRIVATE_GET_MESSAGE:    Node.readMessage,
	event.PRIVATE_DELETE_CHAT:    Node.deleteChat,
	event.PRIVATE_DELETE_MESSAGE: Node.deleteMessage,

	event.PRIVATE_POST_USER: Node.editProfile,
	event.PUBLIC_GET_USER:   Node.readUser,

	event.PRIVATE_POST_UPLOAD_IMAGE:      Node.upload,
	event.PRIVATE_POST_UPLOAD_VIDEO:      Node.upload,
	event.PRIVATE_POST_UPLOAD_CHAT_IMAGE: Node.upload,
	event.PRIVATE_POST_UPLOAD_CHAT_VIDEO: Node.upload,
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
	resp.RecoveryPhrase = ""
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

// Node answers the routes in its table: it refuses unpairing and node updates,
// turns settings writes into no-ops and keeps visitors' tweets, chats and
// profile edits in memory, showing them alongside the node's own and never
// sending them on. Visitors may edit and delete only what they wrote.
type Node struct {
	node

	ownerId string
	tweets  *guestTweets
	chats   *guestChats
	profile *guestProfile
}

func NewNode(inner node, ownerId string) Node {
	return Node{
		node: inner, ownerId: ownerId,
		tweets: newGuestTweets(), chats: newGuestChats(), profile: newGuestProfile(),
	}
}

func (n Node) SelfStream(from, to warpnet.WarpPeerID, path stream.WarpRoute, data any) ([]byte, error) {
	answer, ok := routes[path]
	if !ok {
		return n.node.SelfStream(from, to, path, data)
	}
	msg, ok := data.(event.Message)
	if !ok {
		return forbidden()
	}
	return answer(n, from, to, path, msg)
}

func (n Node) refuse(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, _ event.Message) ([]byte, error) {
	return forbidden()
}

func (n Node) echo(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	return msg.Body, nil
}

func (n Node) postTweet(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var t domain.Tweet
	if err := json.Unmarshal(msg.Body, &t); err != nil {
		return nil, err
	}
	if t.UserId == "" || (t.Text == "" && !t.IsSponsored()) || len(t.Text) > tweetBytesLimit {
		return badRequest("empty or too long tweet")
	}
	return json.Marshal(n.tweets.add(t))
}

func (n Node) editTweet(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.EditTweetEvent
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return nil, err
	}
	if ev.Text == "" || len(ev.Text) > tweetBytesLimit {
		return badRequest("empty or too long tweet")
	}
	if t, ok := n.tweets.edit(ev.TweetId, ev.Text); ok {
		return json.Marshal(t)
	}
	return forbidden()
}

func (n Node) deleteTweet(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.DeleteTweetEvent
	if json.Unmarshal(msg.Body, &ev) == nil && n.tweets.remove(ev.TweetId) {
		return []byte(event.Accepted), nil
	}
	return forbidden()
}

// readTweets puts visitors' tweets on top of the first page of the timeline,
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

func (n Node) readTweet(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.GetTweetEvent
	if json.Unmarshal(msg.Body, &ev) == nil {
		if t, ok := n.tweets.get(ev.TweetId); ok {
			return json.Marshal(t)
		}
	}
	return n.node.SelfStream(from, to, path, msg)
}

// tweetStats counts visitors' replies in; a visitor's tweet has no stats on
// the node.
func (n Node) tweetStats(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.GetTweetStatsEvent
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return n.node.SelfStream(from, to, path, msg)
	}
	replies := uint64(len(n.tweets.replies(ev.TweetId)))
	if _, own := n.tweets.get(ev.TweetId); own {
		return json.Marshal(event.TweetStatsResponse{TweetId: ev.TweetId, RepliesCount: replies})
	}
	bt, err := n.node.SelfStream(from, to, path, msg)
	var stats event.TweetStatsResponse
	if err != nil || replies == 0 || json.Unmarshal(bt, &stats) != nil || stats.TweetId == "" {
		return bt, err
	}
	stats.RepliesCount += replies
	return json.Marshal(stats)
}

func (n Node) postChat(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.NewChatEvent
	if err := json.Unmarshal(msg.Body, &ev); err != nil {
		return nil, err
	}
	c, ok := n.chats.open(ev)
	if !ok {
		return badRequest("owner ID or other user ID is invalid")
	}
	return json.Marshal(c)
}

func (n Node) postMessage(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var m domain.ChatMessage
	if err := json.Unmarshal(msg.Body, &m); err != nil {
		return nil, err
	}
	if !strings.Contains(m.ChatId, ":") || m.SenderId == "" || m.ReceiverId == "" {
		return badRequest("message parameters are invalid")
	}
	if m.Text == "" && len(m.ImageKeys) == 0 && m.VideoKey == nil {
		return badRequest("empty message")
	}
	if utf8.RuneCountInString(m.Text) > messageRuneLimit {
		return badRequest("message is too long")
	}
	return json.Marshal(n.chats.add(m))
}

// readChats puts visitors' chats on top of the first page of the node's.
func (n Node) readChats(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, path, msg)
	var ev event.GetAllChatsEvent
	if json.Unmarshal(msg.Body, &ev) != nil || (ev.Cursor != nil && *ev.Cursor != "") {
		return bt, err
	}
	own := n.chats.list()
	if len(own) == 0 {
		return bt, err
	}
	var resp event.ChatsResponse
	if err != nil || json.Unmarshal(bt, &resp) != nil {
		resp = event.ChatsResponse{UserId: ev.UserId}
	}
	resp.Chats = mergeChats(own, resp.Chats)
	return json.Marshal(resp)
}

func (n Node) readChat(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, path, msg)
	var ev event.GetChatEvent
	if json.Unmarshal(msg.Body, &ev) != nil {
		return bt, err
	}
	own, ok := n.chats.chat(ev.ChatId)
	if !ok {
		return bt, err
	}
	var stored domain.Chat
	if err == nil && json.Unmarshal(bt, &stored) == nil && stored.Id != "" {
		own = mergeChats([]domain.Chat{own}, []domain.Chat{stored})[0]
	}
	return json.Marshal(own)
}

func (n Node) readMessages(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, path, msg)
	var ev event.GetAllMessagesEvent
	if json.Unmarshal(msg.Body, &ev) != nil || (ev.Cursor != nil && *ev.Cursor != "") {
		return bt, err
	}
	own := n.chats.messages(ev.ChatId)
	if len(own) == 0 {
		return bt, err
	}
	var resp event.ChatMessagesResponse
	if err != nil || json.Unmarshal(bt, &resp) != nil {
		resp = event.ChatMessagesResponse{}
	}
	resp.ChatId = ev.ChatId
	resp.Messages = append(own, resp.Messages...)
	return json.Marshal(resp)
}

func (n Node) readMessage(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.GetMessageEvent
	if json.Unmarshal(msg.Body, &ev) == nil {
		if m, ok := n.chats.message(ev.ChatId, ev.Id); ok {
			return json.Marshal(m)
		}
	}
	return n.node.SelfStream(from, to, path, msg)
}

func (n Node) deleteChat(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.DeleteChatEvent
	if json.Unmarshal(msg.Body, &ev) == nil && n.chats.removeChat(ev.ChatId) {
		return []byte(event.Accepted), nil
	}
	return forbidden()
}

func (n Node) deleteMessage(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
	var ev event.DeleteMessageEvent
	if json.Unmarshal(msg.Body, &ev) == nil && n.chats.removeMessage(ev.ChatId, ev.Id) {
		return []byte(event.Accepted), nil
	}
	return forbidden()
}

func (n Node) editProfile(_, _ warpnet.WarpPeerID, _ stream.WarpRoute, msg event.Message) ([]byte, error) {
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

func (n Node) readUser(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	bt, err := n.node.SelfStream(from, to, path, msg)
	var u domain.User
	if err != nil || json.Unmarshal(bt, &u) != nil || u.Id != n.ownerId {
		return bt, err
	}
	return json.Marshal(n.profile.apply(u))
}

// maxUploadBytes keeps each uploaded file, base64 and the metadata the node
// embeds, under the 1 MB in-memory Badger takes for a value; past it Badger
// answers with a dump of the value instead of a reason.
const maxUploadBytes = 1_000_000

// upload refuses files the in-memory database cannot hold.
func (n Node) upload(from, to warpnet.WarpPeerID, path stream.WarpRoute, msg event.Message) ([]byte, error) {
	var files map[string]any
	if json.Unmarshal(msg.Body, &files) == nil {
		for _, f := range files {
			if s, ok := f.(string); ok && len(s) > maxUploadBytes {
				return json.Marshal(event.ResponseError{
					Code:    http.StatusRequestEntityTooLarge,
					Message: "the demo node takes files up to 700 KB",
				})
			}
		}
	}
	return n.node.SelfStream(from, to, path, msg)
}

type streamHost interface {
	SetStreamHandler(pid warpnet.WarpProtocolID, handler warpnet.StreamHandler)
}

type deviceList interface {
	GetNodeIDs() ([]string, error)
}

// ServeDevices takes over the node's libp2p handlers for the routes in the
// table; call it after the node has started. Paired phones reach the node
// over libp2p, not the bridge, and get Node's answers too. Other peers get the
// node's own, so they never see what visitors wrote. Either way, what reaches
// the node goes through its own checks, as from the peer that signed it.
func (n Node) ServeDevices(h streamHost, devices deviceList) {
	serve := func(s warpnet.WarpStream) { n.serveDevice(s, devices) }
	for path := range routes {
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

func paired(devices deviceList, peer warpnet.WarpPeerID) bool {
	ids, err := devices.GetNodeIDs()
	return err == nil && slices.Contains(ids, peer.String())
}

func forbidden() ([]byte, error) {
	return json.Marshal(event.ResponseError{Code: http.StatusForbidden, Message: "not available on the demo node"})
}

func badRequest(message string) ([]byte, error) {
	return json.Marshal(event.ResponseError{Code: http.StatusBadRequest, Message: message})
}

// PathIsDemo is the public probe the dashboard uses to show "Enter the demo".
const PathIsDemo = "/is-demo"

func ServeIsDemo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte("true"))
}
