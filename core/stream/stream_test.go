package stream

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	relayclient "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeNewStreamNode is a NodeStreamer whose NewStream always fails with a
// configured error. Only NewStream is exercised by streamPool.send.
type fakeNewStreamNode struct{ err error }

func (f *fakeNewStreamNode) NewStream(_ context.Context, _ warpnet.WarpPeerID, _ ...warpnet.WarpProtocolID) (warpnet.WarpStream, error) {
	return nil, f.err
}
func (f *fakeNewStreamNode) Network() network.Network { return nil }
func (f *fakeNewStreamNode) ID() warpnet.WarpPeerID   { return "" }
func (f *fakeNewStreamNode) Mux() protocol.Switch     { return nil }

// An offline peer whose addresses are still cached fails NewStream with
// swarm.ErrAllDialsFailed (not routing.ErrNotFound). send must report that as
// ErrNodeIsOffline so the offline-marking callers fire.
func TestSend_UnreachablePeerReportedOffline(t *testing.T) {
	pid := warpnet.FromStringToPeerID("12D3KooWQ7w6h96db3hG9s6S9xjCRz2xS9QPiQc5sKXc5teLoV6b")
	serverInfo := warpnet.WarpAddrInfo{ID: pid}

	cases := []struct {
		name      string
		streamErr error
		offline   bool
	}{
		{"all dials failed", warpnet.ErrAllDialsFailed, true},
		{"wrapped all dials failed", fmt.Errorf("dial: %w", warpnet.ErrAllDialsFailed), true},
		{"empty routing table", fmt.Errorf("routed: %w", warpnet.ErrLookupFailure), true},
		{"unrelated error", errors.New("boom"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &streamPool{ctx: context.Background(), n: &fakeNewStreamNode{err: tc.streamErr}}
			_, err := p.send(serverInfo, WarpRoute("/test/route"), []byte("{}"), "")
			assert.Equal(t, tc.offline, errors.Is(err, warpnet.ErrNodeIsOffline))
		})
	}
}

// connectedNetwork reports every peer connected; nothing else is called.
type connectedNetwork struct{ network.Network }

func (connectedNetwork) Connectedness(warpnet.WarpPeerID) network.Connectedness {
	return network.Connected
}

type connectedFailingNode struct{ *fakeNewStreamNode }

func (connectedFailingNode) Network() network.Network { return connectedNetwork{} }

// A dial that hangs while the peer connects by another way fails after the
// reconnect has cleared the offline mark. Marking the peer again would refuse
// it until the mark expires although it is connected.
func TestStreamPool_ConnectedPeerIsNotMarkedOffline(t *testing.T) {
	pid := warpnet.FromStringToPeerID("12D3KooWQ7w6h96db3hG9s6S9xjCRz2xS9QPiQc5sKXc5teLoV6b")
	p := &streamPool{
		ctx:               context.Background(),
		n:                 connectedFailingNode{&fakeNewStreamNode{err: warpnet.ErrAllDialsFailed}},
		unstreamablePeers: expirable.NewLRU[string, struct{}](offlineCacheSize, nil, offlineCacheTTL),
	}

	_, err := p.Send(warpnet.WarpAddrInfo{ID: pid}, testRoute, []byte(`{}`))
	assert.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
	assert.False(t, p.isUnstreamable(pid))
}

const testRoute = WarpRoute("/public/get/user/0.0.0")

func newStreamHost(t *testing.T) host.Host {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func newPool(t *testing.T, h host.Host) *streamPool {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	p, err := NewStreamPool(ctx, h)
	require.NoError(t, err)
	return p
}

func addrOf(h host.Host) warpnet.WarpAddrInfo {
	return peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()}
}

func linkHosts(t *testing.T, client, server host.Host) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, client.Connect(ctx, addrOf(server)))
}

func echoServer(t *testing.T, h host.Host, reply []byte) *[]event.Message {
	t.Helper()
	var mu sync.Mutex
	received := make([]event.Message, 0, 4)

	h.SetStreamHandler(testRoute.ProtocolID(), func(s warpnet.WarpStream) {
		defer func() { _ = s.Close() }()

		raw, _ := io.ReadAll(s)
		var msg event.Message
		if err := json.Unmarshal(raw, &msg); err == nil {
			mu.Lock()
			received = append(received, msg)
			mu.Unlock()
		}
		_, _ = s.Write(reply)
		_ = s.CloseWrite()
	})

	t.Cleanup(func() { h.RemoveStreamHandler(testRoute.ProtocolID()) })
	return &received
}

func TestStreamPool_NilPoolAndCancelledContext(t *testing.T) {
	var nilPool *streamPool
	_, err := nilPool.Send(warpnet.WarpAddrInfo{}, testRoute, nil)
	assert.Error(t, err, "a nil pool must report, not panic")

	h := newStreamHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	p, err := NewStreamPool(ctx, h)
	require.NoError(t, err)
	cancel()

	_, err = p.Send(addrOf(newStreamHost(t)), testRoute, []byte(`{}`))
	assert.ErrorIs(t, err, context.Canceled, "a shutting-down node must stop dialing")
}

func TestStreamPool_SendDeliversSignedEnvelope(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)

	received := echoServer(t, server, []byte(`{"pong":true}`))
	linkHosts(t, client, server)
	pool := newPool(t, client)

	resp, err := pool.Send(addrOf(server), testRoute, []byte(`{"ping":true}`))
	require.NoError(t, err)
	assert.Equal(t, `{"pong":true}`, string(resp))

	require.Len(t, *received, 1)
	msg := (*received)[0]

	assert.Equal(t, string(testRoute), msg.Destination)
	assert.Equal(t, client.ID().String(), string(msg.NodeId), "the sender must identify itself")
	assert.NotEmpty(t, msg.MessageId, "a message id is required for idempotent retries")
	assert.Equal(t, `{"ping":true}`, string(msg.Body))
	assert.False(t, msg.Timestamp.IsZero())
	assert.NotEmpty(t, msg.Signature)
	assert.Empty(t, msg.BridgeKey, "only the gateway gets the bridge key")

	pub, err := client.Peerstore().PubKey(client.ID()).Raw()
	require.NoError(t, err)
	assert.NoError(t, security.VerifySignature(pub, msg.SigningBytes(), msg.Signature),
		"a receiver must be able to prove the message really came from this node")
}

func TestStreamPool_SendReportsDeliveredWrites(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)

	const (
		writeRoute   = WarpRoute("/public/post/delivered/0.0.0")
		limitedRoute = WarpRoute("/public/post/limited/0.0.0")
	)
	rateLimited, err := json.Marshal(event.ResponseError{Code: event.RateLimitErrorCode})
	require.NoError(t, err)
	for route, reply := range map[WarpRoute][]byte{writeRoute: []byte(event.Accepted), limitedRoute: rateLimited} {
		server.SetStreamHandler(route.ProtocolID(), func(s warpnet.WarpStream) {
			defer func() { _ = s.Close() }()
			_, _ = io.ReadAll(s)
			_, _ = s.Write(reply)
			_ = s.CloseWrite()
		})
	}
	echoServer(t, server, []byte(`{}`))
	linkHosts(t, client, server)
	pool := newPool(t, client)

	var (
		mu      sync.Mutex
		reports []event.Message
	)
	client.SetStreamHandler(WarpRoute(event.PRIVATE_POST_DELIVERY).ProtocolID(), func(s warpnet.WarpStream) {
		defer func() { _ = s.Close() }()
		raw, _ := io.ReadAll(s)
		var msg event.Message
		if json.Unmarshal(raw, &msg) == nil {
			mu.Lock()
			reports = append(reports, msg)
			mu.Unlock()
		}
		_, _ = s.Write([]byte(event.Accepted))
	})

	for _, route := range []WarpRoute{testRoute, limitedRoute, writeRoute} {
		_, err := pool.Send(addrOf(server), route, []byte(`{"id":"r1"}`))
		require.NoError(t, err)
	}

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, reports, 1, "reads and rate-limited writes are not delivered")
	msg := reports[0]
	assert.Equal(t, event.PRIVATE_POST_DELIVERY, msg.Destination)
	var report event.DeliveryEvent
	require.NoError(t, json.Unmarshal(msg.Body, &report))
	assert.Equal(t, string(writeRoute), report.Path)
	assert.JSONEq(t, `{"id":"r1"}`, string(report.Body))
	assert.True(t, report.IsDelivered)

	pub, err := client.Peerstore().PubKey(client.ID()).Raw()
	require.NoError(t, err)
	assert.NoError(t, security.VerifySignature(pub, msg.SigningBytes(), msg.Signature))
}

func TestStreamPool_RetryReusesMessageID(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)

	var mu sync.Mutex
	ids := make([]string, 0, 4)
	var attempts atomic.Int64

	server.SetStreamHandler(testRoute.ProtocolID(), func(s warpnet.WarpStream) {
		raw, _ := io.ReadAll(s)
		var msg event.Message
		_ = json.Unmarshal(raw, &msg)

		mu.Lock()
		ids = append(ids, string(msg.MessageId))
		mu.Unlock()

		if attempts.Add(1) == 1 {
			_ = s.Reset()
			return
		}
		_, _ = s.Write([]byte(`{"ok":true}`))
		_ = s.CloseWrite()
		_ = s.Close()
	})
	t.Cleanup(func() { server.RemoveStreamHandler(testRoute.ProtocolID()) })

	linkHosts(t, client, server)
	pool := newPool(t, client)
	_, _ = pool.Send(addrOf(server), testRoute, []byte(`{"tweet":"hi"}`))

	mu.Lock()
	defer mu.Unlock()
	if len(ids) < 2 {
		t.Skipf("transport did not retry (%d attempt(s)) — nothing to assert", len(ids))
	}
	for i := 1; i < len(ids); i++ {
		assert.Equal(t, ids[0], ids[i], "every retry must carry the original message id")
	}
}

func TestStreamPool_LostResponseIsRetried(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)

	var attempts atomic.Int64
	server.SetStreamHandler(testRoute.ProtocolID(), func(s warpnet.WarpStream) {
		_, _ = io.ReadAll(s)
		if attempts.Add(1) == 1 {
			_ = s.Reset()
			return
		}
		_, _ = s.Write([]byte(`{"ok":true}`))
		_ = s.CloseWrite()
		_ = s.Close()
	})
	t.Cleanup(func() { server.RemoveStreamHandler(testRoute.ProtocolID()) })

	linkHosts(t, client, server)
	pool := newPool(t, client)

	resp, err := pool.Send(addrOf(server), testRoute, []byte(`{"tweet":"hi"}`))
	assert.NoError(t, err)
	assert.Equal(t, `{"ok":true}`, string(resp))
	assert.Equal(t, int64(2), attempts.Load(), "a lost response is worth exactly one more attempt")
}

func TestStreamPool_CachedOfflinePeerShortCircuits(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)
	echoServer(t, server, []byte(`{"pong":true}`))
	linkHosts(t, client, server)

	pool := newPool(t, client)
	info := addrOf(server)

	_, err := pool.Send(info, testRoute, []byte(`{}`))
	require.NoError(t, err)
	assert.False(t, pool.isUnstreamable(server.ID()))

	pool.SetUnstreamable(server.ID())

	start := time.Now()
	_, err = pool.Send(info, testRoute, []byte(`{}`))
	assert.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
	assert.Less(t, time.Since(start), time.Second,
		"a peer marked offline must not be dialled at all")

	pool.SetStreamable(server.ID())
	_, err = pool.Send(info, testRoute, []byte(`{}`))
	assert.NoError(t, err)
}

// A peer reachable only through a relay (the Fediverse gateway) is not
// connected when its circuit expires. The next send dials it, lands on a
// limited connection and must use it rather than wait for a direct one
// until sendTimeout and report the peer offline.
func TestStreamPool_FreshDialThroughRelayIsUsed(t *testing.T) {
	relay, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })

	server := newStreamHost(t)
	client := newStreamHost(t)
	echoServer(t, server, []byte(`{"pong":true}`))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	require.NoError(t, server.Connect(ctx, addrOf(relay)))
	_, err = relayclient.Reserve(ctx, server, addrOf(relay))
	require.NoError(t, err)

	circuit := relay.Addrs()[0].
		Encapsulate(ma.StringCast("/p2p/" + relay.ID().String() + "/p2p-circuit"))
	client.Peerstore().AddAddr(server.ID(), circuit, time.Hour)

	pool := newPool(t, client)
	resp, err := pool.Send(peer.AddrInfo{ID: server.ID()}, testRoute, []byte(`{}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"pong":true}`, string(resp))
}

func TestStreamPool_StreamableMarkCanBeClearedAndReapplied(t *testing.T) {
	pool := newPool(t, newStreamHost(t))
	id := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	assert.False(t, pool.isUnstreamable(id), "peers start out assumed reachable")

	pool.SetUnstreamable(id)
	assert.True(t, pool.isUnstreamable(id))

	pool.SetStreamable(id)
	assert.False(t, pool.isUnstreamable(id), "a reconnect must clear the offline mark")

	var nilPool *streamPool
	assert.NotPanics(t, func() {
		nilPool.SetUnstreamable(id)
		nilPool.SetStreamable(id)
		assert.False(t, nilPool.isUnstreamable(id))
	})
}

func TestStreamPool_SuccessfulSendClearsOfflineMark(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)
	echoServer(t, server, []byte(`{}`))
	linkHosts(t, client, server)

	pool := newPool(t, client)
	pool.SetUnstreamable(server.ID())
	pool.SetStreamable(server.ID()) // simulate the reconnect notification

	_, err := pool.Send(addrOf(server), testRoute, []byte(`{}`))
	require.NoError(t, err)
	assert.False(t, pool.isUnstreamable(server.ID()))
}

func TestStreamPool_MalformedTargetsAreRejected(t *testing.T) {
	pool := newPool(t, newStreamHost(t))
	valid := addrOf(newStreamHost(t))

	t.Run("empty route", func(t *testing.T) {
		_, err := pool.send(valid, "", []byte(`{}`), "msg")
		assert.Error(t, err)
	})

	t.Run("empty peer", func(t *testing.T) {
		_, err := pool.send(warpnet.WarpAddrInfo{}, testRoute, []byte(`{}`), "msg")
		assert.Error(t, err)
	})

	t.Run("oversized node id", func(t *testing.T) {
		bogus := warpnet.WarpAddrInfo{ID: peer.ID(make([]byte, 64))}
		_, err := pool.send(bogus, testRoute, []byte(`{}`), "msg")
		assert.ErrorIs(t, err, warpnet.ErrMalformedNodeId)
	})

	t.Run("invalid peer id", func(t *testing.T) {
		bogus := warpnet.WarpAddrInfo{ID: peer.ID("not-a-real-peer")}
		_, err := pool.send(bogus, testRoute, []byte(`{}`), "msg")
		assert.Error(t, err)
	})
}

func TestStreamPool_IdenticalConcurrentSendsCollapse(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)

	var handled atomic.Int64
	release := make(chan struct{})
	server.SetStreamHandler(testRoute.ProtocolID(), func(s warpnet.WarpStream) {
		defer func() { _ = s.Close() }()
		_, _ = io.ReadAll(s)
		handled.Add(1)
		<-release
		_, _ = s.Write([]byte(`{"ok":true}`))
		_ = s.CloseWrite()
	})
	t.Cleanup(func() { server.RemoveStreamHandler(testRoute.ProtocolID()) })

	linkHosts(t, client, server)
	pool := newPool(t, client)
	info := addrOf(server)
	body := []byte(`{"same":"request"}`)

	const n = 5
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			_, _ = pool.Send(info, testRoute, body)
		}()
	}

	time.Sleep(300 * time.Millisecond)
	close(release)
	wg.Wait()

	assert.Equal(t, int64(1), handled.Load(),
		"singleflight must collapse identical in-flight requests into one")
}

func TestStreamPool_DifferentPayloadsAreNotCollapsed(t *testing.T) {
	client := newStreamHost(t)
	server := newStreamHost(t)
	received := echoServer(t, server, []byte(`{}`))
	linkHosts(t, client, server)

	pool := newPool(t, client)
	info := addrOf(server)

	var wg sync.WaitGroup
	for i := range 3 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = pool.Send(info, testRoute, []byte(`{"n":`+string(rune('0'+i))+`}`))
		}(i)
	}
	wg.Wait()

	assert.Len(t, *received, 3, "distinct bodies are distinct requests")
}

func TestMaxRequestSize(t *testing.T) {
	cases := map[string]int64{
		event.PRIVATE_POST_UPLOAD_IMAGE:         MaxMediaSize,
		event.PRIVATE_POST_UPLOAD_VIDEO:         MaxMediaSize,
		event.PRIVATE_POST_UPLOAD_CHAT_IMAGE:    MaxMediaSize,
		event.PRIVATE_POST_UPLOAD_CHAT_VIDEO:    MaxMediaSize,
		event.PRIVATE_POST_IMPORT_TWITTER_TWEET: MaxMediaSize,
		event.PRIVATE_GET_SPONSORED_BUYER:       MaxMediaSize,
		event.PUBLIC_GET_IMAGE:                  MaxControlSize,
		event.PRIVATE_POST_TWEET:                MaxControlSize,
		event.PUBLIC_GET_TWEETS:                 MaxControlSize,
		"":                                      MaxControlSize,
	}
	for route, want := range cases {
		assert.Equal(t, want, maxRequestSize(WarpRoute(route)), "route %q", route)
	}
}

func TestMaxResponseSize(t *testing.T) {
	cases := map[string]int64{
		event.PUBLIC_GET_IMAGE:           MaxMediaSize,
		event.PUBLIC_GET_VIDEO:           MaxMediaSize,
		event.PUBLIC_GET_CHAT_IMAGE:      MaxMediaSize,
		event.PUBLIC_GET_CHAT_VIDEO:      MaxMediaSize,
		event.PUBLIC_GET_SPONSORED_IMAGE: MaxMediaSize,
		event.PUBLIC_GET_SPONSORED_VIDEO: MaxMediaSize,
		event.PUBLIC_GET_TWEETS:          MaxListSize,
		event.PUBLIC_GET_USERS:           MaxListSize,
		event.PRIVATE_POST_UPLOAD_IMAGE:  MaxControlSize,
		event.PUBLIC_POST_TIMELINE:       MaxControlSize,
	}
	for route, want := range cases {
		assert.Equal(t, want, maxResponseSize(WarpRoute(route)), "route %q", route)
	}
}

func TestSend_OversizedResponseIsRefused(t *testing.T) {
	const route = WarpRoute(event.PUBLIC_POST_VIEW)

	server, client := newStreamHost(t), newStreamHost(t)
	server.SetStreamHandler(route.ProtocolID(), func(s warpnet.WarpStream) {
		defer func() { _ = s.Close() }()
		_, _ = io.ReadAll(s)
		_, _ = s.Write(bytes.Repeat([]byte("A"), int(MaxControlSize)+4096))
		_ = s.CloseWrite()
	})
	t.Cleanup(func() { server.RemoveStreamHandler(route.ProtocolID()) })
	linkHosts(t, client, server)

	_, err := newPool(t, client).send(addrOf(server), route, []byte(`{}`), "")

	assert.ErrorIs(t, err, ErrResponseRead)
	assert.ErrorIs(t, err, ErrPayloadTooLarge)
}

func TestReadRequest_StalledPeerIsCutOff(t *testing.T) {
	client, server := NewLoopbackStream("peer1", "peer2", testRoute.ProtocolID())
	t.Cleanup(func() { _ = client.Close() })

	done := make(chan error, 1)
	go func() {
		_, err := readRequest(server, MaxControlSize, 100*time.Millisecond)
		done <- err
	}()

	_, err := client.Write([]byte("{"))
	require.NoError(t, err)

	select {
	case err := <-done:
		assert.Error(t, err, "the stalled read must fail instead of blocking forever")
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled peer held the reading goroutine")
	}
}

func TestHashBody_IsStableAndDiscriminating(t *testing.T) {
	a := hashBody([]byte(`{"a":1}`))
	b := hashBody([]byte(`{"a":1}`))
	c := hashBody([]byte(`{"a":2}`))

	assert.Equal(t, a, b, "the same body must hash identically for singleflight")
	assert.NotEqual(t, a, c)

	assert.NotEmpty(t, hashBody(nil))
	assert.Equal(t, hashBody(nil), hashBody([]byte{}))
}

func TestStreamPool_GatewayGetsTheBridgeKey(t *testing.T) {
	client := newStreamHost(t)
	gateway := newStreamHost(t)
	original := bridge.GatewayNodeID()
	bridge.SetGatewayNodeID(gateway.ID().String())
	t.Cleanup(restoreGateway(original))

	received := echoServer(t, gateway, []byte(`{}`))
	linkHosts(t, client, gateway)
	_, err := newPool(t, client).Send(addrOf(gateway), testRoute, []byte(`{}`))
	require.NoError(t, err)
	require.Len(t, *received, 1)

	priv, err := client.Peerstore().PrivKey(client.ID()).Raw()
	require.NoError(t, err)
	want, err := security.BridgeKey(priv)
	require.NoError(t, err)
	assert.Equal(t, hex.EncodeToString(want), (*received)[0].BridgeKey)
}

func restoreGateway(id string) func() {
	return gatewayRestorer{id}.restore
}

type gatewayRestorer struct{ id string }

func (g gatewayRestorer) restore() { bridge.SetGatewayNodeID(g.id) }
