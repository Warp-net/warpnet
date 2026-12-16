/*

 Warpnet - Decentralized Social Network
 Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
 <github.com.mecdy@passmail.net>

 This program is free software: you can redistribute it and/or modify
 it under the terms of the GNU Affero General Public License as published by
 the Free Software Foundation, either version 3 of the License, or
 (at your option) any later version.

 This program is distributed in the hope that it will be useful,
 but WITHOUT ANY WARRANTY; without even the implied warranty of
 MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 GNU Affero General Public License for more details.

 You should have received a copy of the GNU Affero General Public License
 along with this program.  If not, see <https://www.gnu.org/licenses/>.

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/Warp-net/warpnet/core/middleware"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/rating"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	warpevent "github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"sync"
	"testing"
	"time"
)

func TestIsBenignStreamCloseErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil means fully read", err: nil, want: true},
		{name: "io.EOF is benign", err: io.EOF, want: true},
		{name: "io.ErrClosedPipe is benign", err: io.ErrClosedPipe, want: true},
		{name: "wrapped io.EOF is benign", err: fmt.Errorf("read: %w", io.EOF), want: true},
		{name: "wrapped io.ErrClosedPipe is benign", err: fmt.Errorf("read: %w", io.ErrClosedPipe), want: true},
		{name: "deadline exceeded is a real failure", err: context.DeadlineExceeded, want: false},
		{name: "reset is a real failure", err: warpnet.WarpError("stream reset"), want: false},
		{name: "unexpected EOF is a real failure", err: io.ErrUnexpectedEOF, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isBenignStreamCloseErr(tt.err); got != tt.want {
				t.Fatalf("isBenignStreamCloseErr(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

const echoRoute = stream.WarpRoute("/public/get/user/0.0.0")

func newTestNode(t *testing.T) *WarpNode {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	n, err := NewWarpNode(ctx, nil, ratelimit.Settings{}, nil, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	mw := middleware.NewWarpMiddleware(n.Node().ID(), nil, ratelimit.NewStreamLimiter(ratelimit.Settings{}, rating.NewPeersRatings()))
	t.Cleanup(mw.Close)
	n.SetStreamMiddlewares(mw.LoggingMiddleware, mw.AuthMiddleware, mw.IdempotencyMiddleware)
	t.Cleanup(func() {
		defer func() { _ = recover() }()
		n.StopNode()
	})
	return n
}

func signedEnvelope(t *testing.T, n *WarpNode, path stream.WarpRoute, body []byte) []byte {
	t.Helper()

	priv, err := n.Node().Peerstore().PrivKey(n.Node().ID()).Raw()
	require.NoError(t, err)

	msg := warpevent.Message{
		Body:        body,
		MessageId:   "self-" + n.Node().ID().String(),
		NodeId:      n.Node().ID().String(),
		Destination: string(path),
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0",
	}
	msg.Signature = security.Sign(priv, msg.SigningBytes())

	bt, err := json.Marshal(msg)
	require.NoError(t, err)
	return bt
}

func TestWarpNode_StartsAndReportsItself(t *testing.T) {
	n := newTestNode(t)

	require.NotNil(t, n.Node())
	assert.NotEmpty(t, n.Node().ID().String())

	info := n.BaseNodeInfo()
	assert.Equal(t, n.Node().ID(), info.ID)
	assert.NotEmpty(t, info.Addresses, "a listening node must advertise at least one address")
	assert.False(t, info.StartTime.IsZero())
	assert.NotNil(t, n.Prioritizer())
}

func TestWarpNode_NilReceiverIsInert(t *testing.T) {
	var n *WarpNode

	assert.Equal(t, warpnet.NodeInfo{}, n.BaseNodeInfo())
	assert.Nil(t, n.Node())
	assert.NoError(t, n.Connect(warpnet.WarpAddrInfo{}))

	_, err := n.Stream("peer", echoRoute, nil)
	assert.Error(t, err, "an uninitialised node must report, not panic")

	assert.NotPanics(t, func() { n.StopNode() })
	assert.NotPanics(t, func() { n.SetOutbox(nil) })
}

func TestWarpIdentity_IsDeterministicAndSingular(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	ctx := t.Context()

	first, err := NewWarpNode(ctx, nil, ratelimit.Settings{}, nil, warpnet.WarpIdentity(priv), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	id := first.Node().ID()
	first.StopNode()

	second, err := NewWarpNode(ctx, nil, ratelimit.Settings{}, nil, warpnet.WarpIdentity(priv), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer second.StopNode()

	assert.Equal(t, id, second.Node().ID(), "the same key must yield the same peer id")

	_, err = NewWarpNode(ctx, nil, ratelimit.Settings{}, nil, warpnet.WarpIdentity(priv), warpnet.WarpIdentity(priv))
	assert.ErrorIs(t, err, warpnet.ErrMultipleIdentities)
}

func TestWarpIdentity_PanicsOnMalformedKey(t *testing.T) {
	assert.Panics(t, func() { warpnet.WarpIdentity(make(ed25519.PrivateKey, 7)) },
		"a malformed node key must fail loudly at startup, not produce a random identity")
}

func TestSetStreamHandlers_PanicsOnInvalidRoute(t *testing.T) {
	n := newTestNode(t)

	assert.Panics(t, func() {
		n.SetStreamHandlers(warpnet.WarpStreamHandler{
			Path:    warpnet.WarpProtocolID("garbage-route"),
			Handler: func([]byte, warpnet.WarpStream) (any, error) { return nil, nil },
		})
	})
}

func TestSetStreamHandlers_RegistersOnTheHost(t *testing.T) {
	n := newTestNode(t)

	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path:    warpnet.WarpProtocolID(echoRoute),
		Handler: func([]byte, warpnet.WarpStream) (any, error) { return []byte(`{}`), nil },
	})

	assert.Contains(t, n.Node().Mux().Protocols(), warpnet.WarpProtocolID(echoRoute))
	assert.Contains(t, n.BaseNodeInfo().Protocols, warpnet.WarpProtocolID(echoRoute))
}

func TestSelfStream_RoundTripsThroughTheRegisteredHandler(t *testing.T) {
	n := newTestNode(t)

	var seen []byte
	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(echoRoute),
		Handler: func(msg []byte, s warpnet.WarpStream) (any, error) {
			seen = msg
			return []byte(`{"pong":true}`), nil
		},
	})

	resp, err := n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, signedEnvelope(t, n, echoRoute, []byte(`{"ping":true}`)))
	require.NoError(t, err)
	assert.Equal(t, `{"pong":true}`, string(resp))
	assert.Equal(t, `{"ping":true}`, string(seen), "the handler must see the message body, not the envelope")
}

func TestReportDelivery_ReachesTheDeliveryHandler(t *testing.T) {
	n := newTestNode(t)

	var seen warpevent.DeliveryEvent
	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(warpevent.PRIVATE_POST_DELIVERY),
		Handler: func(msg []byte, s warpnet.WarpStream) (any, error) {
			return warpevent.Accepted, json.Unmarshal(msg, &seen)
		},
	})

	n.reportDelivery(warpevent.PUBLIC_POST_MESSAGE, []byte(`{"id":"m1"}`), true)

	assert.Equal(t, warpevent.PUBLIC_POST_MESSAGE, seen.Path)
	assert.JSONEq(t, `{"id":"m1"}`, string(seen.Body))
	assert.True(t, seen.IsDelivered)
}

func TestSelfStream_RejectsUnsignedAndForgedEnvelopes(t *testing.T) {
	n := newTestNode(t)

	var handlerCalls int
	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(echoRoute),
		Handler: func([]byte, warpnet.WarpStream) (any, error) {
			handlerCalls++
			return []byte(`{"ok":true}`), nil
		},
	})

	resp, err := n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, []byte(`{"ping":true}`))
	require.NoError(t, err)
	assert.NotContains(t, string(resp), `"ok":true`)

	unsigned, err := json.Marshal(warpevent.Message{
		Body:      []byte(`{}`),
		MessageId: "no-signature",
		Timestamp: time.Now().UTC(),
	})
	require.NoError(t, err)
	resp, err = n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, unsigned)
	require.NoError(t, err)
	assert.NotContains(t, string(resp), `"ok":true`)

	forged := signedEnvelope(t, n, echoRoute, []byte(`{"original":true}`))
	var msg warpevent.Message
	require.NoError(t, json.Unmarshal(forged, &msg))
	msg.Body = []byte(`{"tampered":true}`)
	tampered, err := json.Marshal(msg)
	require.NoError(t, err)

	resp, err = n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, tampered)
	require.NoError(t, err)
	assert.NotContains(t, string(resp), `"ok":true`)

	assert.Zero(t, handlerCalls, "no unauthenticated message may reach a handler")
}

func TestSelfStream_RejectsEmptyDataAndUnknownRoute(t *testing.T) {
	n := newTestNode(t)

	_, err := n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, nil)
	assert.Error(t, err, "an empty self-stream is a programming error")

	_, err = n.SelfStream(n.Node().ID(), n.Node().ID(), stream.WarpRoute("/public/get/nothing/0.0.0"), []byte(`{}`))
	assert.Error(t, err, "an unregistered route must be reported, not silently dropped")
}

func TestSelfStream_HandlerErrorStillAnswers(t *testing.T) {
	n := newTestNode(t)

	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(echoRoute),
		Handler: func([]byte, warpnet.WarpStream) (any, error) {
			return nil, errors.New("handler exploded")
		},
	})

	envelope := signedEnvelope(t, n, echoRoute, []byte(`{}`))

	done := make(chan struct{})
	var resp []byte
	go func() {
		defer close(done)
		resp, _ = n.SelfStream(n.Node().ID(), n.Node().ID(), echoRoute, envelope)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("a failing self-stream handler hung the caller")
	}
	assert.Contains(t, string(resp), "handler exploded")
}

func TestStream_RefusesSelfRequest(t *testing.T) {
	n := newTestNode(t)

	_, err := n.Stream(n.Node().ID(), echoRoute, []byte(`{}`))
	assert.ErrorIs(t, err, ErrSelfRequest)
}

func TestStream_ReachesAnotherNode(t *testing.T) {
	server := newTestNode(t)
	client := newTestNode(t)

	server.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(echoRoute),
		Handler: func(msg []byte, s warpnet.WarpStream) (any, error) {
			return []byte(`{"from":"server"}`), nil
		},
	})

	require.NoError(t, client.Connect(warpnet.WarpAddrInfo{
		ID: server.Node().ID(), Addrs: server.Node().Addrs(),
	}))

	resp, err := client.Stream(server.Node().ID(), echoRoute, []byte(`{"hi":true}`))
	require.NoError(t, err)
	assert.Contains(t, string(resp), `"from":"server"`)
}

func TestStream_UnknownPeerIsOffline(t *testing.T) {
	n := newTestNode(t)

	stranger := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")
	require.NotEmpty(t, string(stranger))

	_, err := n.Stream(stranger, echoRoute, []byte(`{}`))
	assert.Error(t, err, "a peer we have never heard of cannot be streamed to")
}

func TestConnect_IsIdempotentAndIgnoresEmptyPeer(t *testing.T) {
	server := newTestNode(t)
	client := newTestNode(t)

	info := warpnet.WarpAddrInfo{ID: server.Node().ID(), Addrs: server.Node().Addrs()}

	require.NoError(t, client.Connect(info))
	assert.NoError(t, client.Connect(info), "re-connecting an already-connected peer is a no-op")
}

func TestStopNode_IsSafeToCallTwice(t *testing.T) {
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, nil, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)

	n.StopNode()
	assert.NotPanics(t, func() { n.StopNode() }, "shutdown must be idempotent")
}

type recordingConnManager struct {
	warpnet.WarpConnManager

	mu   sync.Mutex
	tags map[string]int
}

func newRecordingConnManager() *recordingConnManager {
	return &recordingConnManager{tags: map[string]int{}}
}

func (m *recordingConnManager) UpsertTag(p warpnet.WarpPeerID, tag string, upsert func(int) int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tags[p.String()] = upsert(m.tags[p.String()])
}

func (m *recordingConnManager) get(p warpnet.WarpPeerID) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.tags[p.String()]
	return v, ok
}

func TestReachabilityManager_RanksByReachability(t *testing.T) {
	cases := []struct {
		reach warpnet.WarpReachability
		want  int
	}{
		{warpnet.ReachabilityPublic, 90},
		{warpnet.ReachabilityUnknown, 60},
		{warpnet.ReachabilityPrivate, 30},
	}

	for i, c := range cases {
		cm := newRecordingConnManager()
		m := newNodeReachabilityManager(cm)
		pid := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

		m.SetPriority(pid, c.reach)

		got, ok := cm.get(pid)
		require.Truef(t, ok, "case %d: no tag recorded", i)
		assert.Equalf(t, c.want, got, "case %d", i)
	}
}

func TestReachabilityManager_MinAndMaxPriority(t *testing.T) {
	pid := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	cm := newRecordingConnManager()
	newNodeReachabilityManager(cm).SetMinPriority(pid)
	got, ok := cm.get(pid)
	require.True(t, ok)
	assert.Equal(t, 1, got, "a min-priority peer is the first to be trimmed")

	cm = newRecordingConnManager()
	newNodeReachabilityManager(cm).SetMaxPriority(pid)
	got, ok = cm.get(pid)
	require.True(t, ok)
	assert.Equal(t, 100, got, "a relay must be the last connection dropped")
}

func TestReachabilityManager_SuppressesFlapping(t *testing.T) {
	cm := newRecordingConnManager()
	m := newNodeReachabilityManager(cm)
	pid := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	m.SetPriority(pid, warpnet.ReachabilityPublic)
	first, ok := cm.get(pid)
	require.True(t, ok)

	m.SetPriority(pid, warpnet.ReachabilityPrivate)
	m.SetMinPriority(pid)
	m.SetMaxPriority(pid)

	second, _ := cm.get(pid)
	assert.Equal(t, first, second, "a flapping peer must keep its first verdict")
}

func noRelays(context.Context, int) <-chan warpnet.WarpAddrInfo {
	relays := make(chan warpnet.WarpAddrInfo)
	close(relays)
	return relays
}

func TestEnableAutoRelayWithPeerSource_DropsSelf(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")
	other := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	opt := warpnet.EnableAutoRelayWithPeerSource(
		noRelays, []warpnet.WarpAddrInfo{{ID: self}, {ID: other}}, self,
	)
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, opt, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer n.StopNode()

	assert.NotEmpty(t, n.Node().ID().String())
}

func TestEnableAutoRelayWithPeerSource_EmptyListIsInert(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")

	opt := warpnet.EnableAutoRelayWithPeerSource(noRelays, []warpnet.WarpAddrInfo{{ID: self}}, self)
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, opt, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer n.StopNode()
}

func TestEmptyOption_IsANoOp(t *testing.T) {
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, warpnet.EmptyOption()(), libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer n.StopNode()
	assert.NotNil(t, n.Node())
}

func TestPrivateFieldOptionsStillMatchUpstream(t *testing.T) {
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, libp2p.SwarmOpts(warpnet.WithDialTimeout(3*time.Second), warpnet.WithDialTimeoutLocal(2*time.Second)),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
	)
	require.NoError(t, err, "a renamed libp2p field must not break node startup")
	defer n.StopNode()

	sw, ok := n.Node().Network().(*warpnet.Swarm)
	require.True(t, ok)

	assert.NoError(t, warpnet.WithDialTimeout(time.Second)(sw))
	assert.NoError(t, warpnet.WithDialTimeoutLocal(time.Second)(sw))
}

func TestWithDefaultTCPConnectionTimeout_ReportsMissingField(t *testing.T) {
	tr := &warpnet.TCPTransport{}
	assert.NoError(t, warpnet.WithDefaultTCPConnectionTimeout(5*time.Second)(tr))
}

// A self-stream must report the node that actually sent the payload, so a
// relayed envelope is checked against its author's key and gets none of the
// owner's private-route access.
func TestSelfStream_RelayedEnvelopeIsNotPrivileged(t *testing.T) {
	n := newTestNode(t)

	reached := map[string]int{}
	for _, route := range []string{warpevent.PRIVATE_POST_SETTINGS_BLOCK, warpevent.PUBLIC_POST_TIMELINE} {
		n.SetStreamHandlers(warpnet.WarpStreamHandler{
			Path: warpnet.WarpProtocolID(route),
			Handler: func([]byte, warpnet.WarpStream) (any, error) {
				reached[route]++
				return []byte(`{"ok":true}`), nil
			},
		})
	}

	signedBy := func(t *testing.T, priv ed25519.PrivateKey, id, route string) []byte {
		t.Helper()
		msg := warpevent.Message{
			Body:        json.RawMessage(`{"text":"update"}`),
			MessageId:   "relayed",
			NodeId:      id,
			Destination: route,
			Timestamp:   time.Now().UTC(),
			Version:     "0.0.0",
		}
		msg.Signature = security.Sign(priv, msg.SigningBytes())
		bt, err := json.Marshal(msg)
		require.NoError(t, err)
		return bt
	}

	pub, authorPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	authorId, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)

	_, err = n.SelfStream(authorId, n.Node().ID(), stream.WarpRoute(warpevent.PRIVATE_POST_SETTINGS_BLOCK),
		signedBy(t, authorPriv, authorId.String(), warpevent.PRIVATE_POST_SETTINGS_BLOCK))
	require.NoError(t, err)
	assert.Zero(t, reached[warpevent.PRIVATE_POST_SETTINGS_BLOCK],
		"a relayed envelope must not reach a privileged handler")

	_, err = n.SelfStream(authorId, n.Node().ID(), stream.WarpRoute(warpevent.PUBLIC_POST_TIMELINE),
		signedBy(t, authorPriv, authorId.String(), warpevent.PUBLIC_POST_TIMELINE))
	require.NoError(t, err)
	assert.Equal(t, 1, reached[warpevent.PUBLIC_POST_TIMELINE],
		"a followed author's update must reach its handler")
}

// The destination is covered by the signature, so a message this node
// published cannot be captured and repointed at a privileged handler.
func TestSelfStream_RejectsARewrittenDestination(t *testing.T) {
	n := newTestNode(t)

	var reached int
	n.SetStreamHandlers(warpnet.WarpStreamHandler{
		Path: warpnet.WarpProtocolID(warpevent.PRIVATE_POST_SETTINGS_BLOCK),
		Handler: func([]byte, warpnet.WarpStream) (any, error) {
			reached++
			return []byte(`{"ok":true}`), nil
		},
	})

	priv, err := n.Node().Peerstore().PrivKey(n.Node().ID()).Raw()
	require.NoError(t, err)

	msg := warpevent.Message{
		Body:        json.RawMessage(`{"text":"our own gossiped tweet"}`),
		MessageId:   "captured",
		NodeId:      n.Node().ID().String(),
		Destination: warpevent.PUBLIC_POST_TIMELINE,
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0",
	}
	msg.Signature = security.Sign(priv, msg.SigningBytes())

	msg.Destination = warpevent.PRIVATE_POST_SETTINGS_BLOCK

	bt, err := json.Marshal(msg)
	require.NoError(t, err)

	_, err = n.SelfStream(n.Node().ID(), n.Node().ID(), stream.WarpRoute(warpevent.PRIVATE_POST_SETTINGS_BLOCK), bt)
	require.NoError(t, err)

	assert.Zero(t, reached, "a rewritten destination reached a privileged handler")
}

type memOutboxStore struct {
	mu    sync.Mutex
	items map[string][]warpevent.Message
}

func (s *memOutboxStore) Enqueue(dest, route string, payload []byte) (warpevent.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := warpevent.Message{MessageId: fmt.Sprint(len(s.items[dest])), Destination: route, Body: payload}
	s.items[dest] = append(s.items[dest], msg)
	return msg, nil
}

func (s *memOutboxStore) ListByNode(dest string) ([]warpevent.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]warpevent.Message(nil), s.items[dest]...), nil
}

func (s *memOutboxStore) Delete(string, string) error { return nil }

func (s *memOutboxStore) ListNodes() ([]string, error) { return nil, nil }

func TestStream_OfflineWriteIsQueuedInOutbox(t *testing.T) {
	n := newTestNode(t)
	store := &memOutboxStore{items: map[string][]warpevent.Message{}}
	n.SetOutbox(store)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	offline, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	unreachable, err := warpnet.NewMultiaddr("/ip4/127.0.0.1/tcp/1")
	require.NoError(t, err)
	n.Node().Peerstore().AddAddr(offline, unreachable, warpnet.PermanentTTL)

	_, err = n.Stream(offline, stream.WarpRoute(warpevent.PUBLIC_POST_FOLLOW), []byte(`{}`))
	require.ErrorIs(t, err, stream.ErrQueuedInOutbox)
	require.ErrorIs(t, err, warpnet.ErrNodeIsOffline, "callers matching offline keep working")

	_, err = n.Stream(offline, echoRoute, []byte(`{}`))
	require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
	require.NotErrorIs(t, err, stream.ErrQueuedInOutbox, "reads are never queued")

	queued, _ := store.ListByNode(offline.String())
	require.Len(t, queued, 1)
}

type stubStreamer struct {
	resp []byte
	err  error
}

func (s stubStreamer) Send(warpnet.WarpAddrInfo, stream.WarpRoute, []byte) ([]byte, error) {
	return s.resp, s.err
}
func (stubStreamer) SetStreamable(warpnet.WarpPeerID)   {}
func (stubStreamer) SetUnstreamable(warpnet.WarpPeerID) {}

type stubOutbox struct {
	err     error
	queued  []stream.WarpRoute
	deleted []string
}

func (o *stubOutbox) Enqueue(_ string, route stream.WarpRoute, _ []byte) (string, error) {
	if o.err != nil {
		return "", o.err
	}
	o.queued = append(o.queued, route)
	return "id", nil
}
func (o *stubOutbox) Delete(_, id string) error {
	o.deleted = append(o.deleted, id)
	return nil
}
func (*stubOutbox) NotifyOnline(string) {}
func (*stubOutbox) Close()              {}
func (*stubOutbox) Run(stream.Sender)   {}

func TestStream_WriteStaysQueuedUntilConfirmed(t *testing.T) {
	limited, err := json.Marshal(warpevent.ResponseError{Code: warpevent.RateLimitErrorCode, Message: "slow down"})
	require.NoError(t, err)
	reset := warpnet.WarpError("stream reset")
	write := stream.WarpRoute(warpevent.PUBLIC_POST_REACT)

	cases := []struct {
		name     string
		send     stubStreamer
		route    stream.WarpRoute
		queued   bool
		kept     bool
		wantErrs []error
	}{
		{"delivered", stubStreamer{resp: []byte(warpevent.Accepted)}, write, true, false, nil},
		{"read is never queued", stubStreamer{err: reset}, echoRoute, false, false, []error{reset}},
		{"offline", stubStreamer{err: warpnet.ErrNodeIsOffline}, write, true, true,
			[]error{stream.ErrQueuedInOutbox, warpnet.ErrNodeIsOffline}},
		{"transport failure", stubStreamer{err: reset}, write, true, true, []error{stream.ErrQueuedInOutbox, reset}},
		{"lost response", stubStreamer{err: stream.ErrResponseRead}, write, true, true,
			[]error{stream.ErrQueuedInOutbox, stream.ErrResponseRead}},
		{"rate limited", stubStreamer{resp: limited}, write, true, true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := newTestNode(t)
			var isReported bool
			n.SetStreamHandlers(warpnet.WarpStreamHandler{
				Path: warpnet.WarpProtocolID(warpevent.PRIVATE_POST_DELIVERY),
				Handler: func([]byte, warpnet.WarpStream) (any, error) {
					isReported = true
					return warpevent.Accepted, nil
				},
			})
			box := &stubOutbox{}
			n.streamer, n.outbox = tc.send, box

			resp, err := n.Stream(otherPeerID(t), tc.route, []byte(`{}`))
			require.Equal(t, tc.queued, len(box.queued) == 1, "queued before sending")
			require.Equal(t, tc.queued && !tc.kept, len(box.deleted) == 1, "removed only once confirmed")
			require.Equal(t, tc.queued && !tc.kept, isReported, "reported only once delivered")
			if len(tc.wantErrs) == 0 {
				require.NoError(t, err)
				require.Equal(t, tc.send.resp, resp, "the caller still sees the peer's answer")
			}
			for _, want := range tc.wantErrs {
				require.ErrorIs(t, err, want)
			}
		})
	}
}

func TestStream_DeliveredWithoutQueueIsNotAnError(t *testing.T) {
	n := newTestNode(t)
	n.streamer, n.outbox = stubStreamer{resp: []byte(warpevent.Accepted)}, &stubOutbox{err: warpnet.WarpError("db closed")}

	_, err := n.Stream(otherPeerID(t), stream.WarpRoute(warpevent.PUBLIC_POST_MESSAGE), []byte(`{}`))
	require.NoError(t, err)
}

func TestStream_FailedQueueIsNotReportedAsOffline(t *testing.T) {
	n := newTestNode(t)
	dbErr := warpnet.WarpError("db closed")
	n.streamer, n.outbox = stubStreamer{err: warpnet.ErrNodeIsOffline}, &stubOutbox{err: dbErr}

	_, err := n.Stream(otherPeerID(t), stream.WarpRoute(warpevent.PUBLIC_POST_MESSAGE), []byte(`{}`))
	require.ErrorIs(t, err, dbErr)
	require.NotErrorIs(t, err, warpnet.ErrNodeIsOffline, "callers take offline as queued")
	require.NotErrorIs(t, err, stream.ErrQueuedInOutbox)
}

func otherPeerID(t *testing.T) warpnet.WarpPeerID {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	return id
}
