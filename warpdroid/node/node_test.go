//go:build mobile

package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	camouflage "github.com/Warp-net/libp2p-camouflage-transport"
	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/muxer/yamux"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	relayclient "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// freshKey returns a 64-byte libp2p Ed25519 private key (seed || pub).
func freshKey(t *testing.T) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	return priv
}

// freshPSK returns a 32-byte PSK; valid length for libp2p PrivateNetwork.
func freshPSK(t *testing.T) []byte {
	t.Helper()
	psk := make([]byte, 32)
	for i := range psk {
		psk[i] = byte(i)
	}
	return psk
}

// newClient requires live bootstrap reachability; these tests exercise the
// preflight validation branches so they don't need a network.

func TestNewClientRejectsMissingPSK(t *testing.T) {
	_, err := newClient(freshKey(t), nil, "testnet", []string{"addr"})
	if err == nil {
		t.Fatal("expected psk required error")
	}
}

func TestNewClientRejectsMissingBootstrap(t *testing.T) {
	_, err := newClient(freshKey(t), freshPSK(t), "testnet", nil)
	if err == nil {
		t.Fatal("expected bootstrap required error")
	}
}

func TestNewClientRejectsInvalidPrivKey(t *testing.T) {
	_, err := newClient([]byte{0x00}, freshPSK(t), "testnet", []string{"addr"})
	if err == nil {
		t.Fatal("expected invalid priv key error")
	}
}

// A bootstrap node the client reaches at start-up must not become the peer
// that requests go to; only connect() pairs.
func TestBootstrapDialLeavesPairedPeerUnset(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	bootstrap, err := libp2p.New(
		libp2p.NoTransports,
		libp2p.Transport(camouflage.NewCamouflageTransport),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.PrivateNetwork(psk),
		libp2p.Security(noise.ID, noise.New),
		libp2p.Muxer(yamux.ID, &muxer),
	)
	if err != nil {
		t.Fatalf("bootstrap host: %v", err)
	}
	defer bootstrap.Close()
	addr := bootstrap.Addrs()[0].String() + "/p2p/" + bootstrap.ID().String()

	cn, err := newClient(freshKey(t), psk, "testnet", []string{addr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()

	if got := cn.host.Network().Connectedness(bootstrap.ID()); got != network.Connected {
		t.Fatalf("expected the bootstrap node to be dialled, got %s", got)
	}
	if cn.isConnected() {
		t.Fatal("a bootstrap node must not count as the paired node")
	}
	if got := cn.connectedness(); got != network.NotConnected.String() {
		t.Fatalf("expected %s before pairing, got %s", network.NotConnected, got)
	}

	if err := cn.connect(addr); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !cn.isConnected() {
		t.Fatal("connect must make the dialled peer the paired node")
	}
}

// The paired node is dialled on all of its addresses at once, so the per-peer
// limits that hold for every other peer must not apply to it.
func TestPairedNodeIsNotLimited(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	newPeer := func() (string, peer.ID) {
		h, err := libp2p.New(
			libp2p.NoTransports,
			libp2p.Transport(camouflage.NewCamouflageTransport),
			libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
			libp2p.PrivateNetwork(psk),
			libp2p.Security(noise.ID, noise.New),
			libp2p.Muxer(yamux.ID, &muxer),
		)
		if err != nil {
			t.Fatalf("peer host: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h.Addrs()[0].String() + "/p2p/" + h.ID().String(), h.ID()
	}
	bootstrapAddr, stranger := newPeer()
	pairedAddr, paired := newPeer()

	cn, err := newClient(freshKey(t), psk, "testnet", []string{bootstrapAddr, pairedAddr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()
	if err := cn.connect(pairedAddr); err != nil {
		t.Fatalf("connect: %v", err)
	}

	var scopes []network.ConnManagementScope
	defer func() {
		for _, scope := range scopes {
			scope.Done()
		}
	}()
	reserve := func(p peer.ID) error {
		scope, err := cn.host.Network().ResourceManager().OpenConnection(
			network.DirOutbound, true, multiaddr.StringCast("/ip4/10.0.0."+strconv.Itoa(len(scopes)+1)+"/tcp/4001"),
		)
		if err != nil {
			return err
		}
		scopes = append(scopes, scope)
		return scope.SetPeer(p)
	}

	const dials = 16
	for i := range dials {
		if err := reserve(paired); err != nil {
			t.Fatalf("dial %d to the paired node: %v", i, err)
		}
	}
	var limited error
	for range dials {
		if limited = reserve(stranger); limited != nil {
			break
		}
	}
	if !errors.Is(limited, network.ErrResourceLimitExceeded) {
		t.Fatalf("expected another peer to stay limited, got %v", limited)
	}
}

// After a pause the next stream dials the paired node itself. When only a relay
// reaches it, the stream must ride that relayed connection instead of waiting
// out its timeout for a direct one.
func TestStreamRidesTheRelayedConnectionItDials(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	host := func(opts ...libp2p.Option) []libp2p.Option {
		return append([]libp2p.Option{
			libp2p.NoTransports,
			libp2p.Transport(camouflage.NewCamouflageTransport),
			libp2p.PrivateNetwork(psk),
			libp2p.Security(noise.ID, noise.New),
			libp2p.Muxer(yamux.ID, &muxer),
		}, opts...)
	}
	relay, err := libp2p.New(host(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)...)
	if err != nil {
		t.Fatalf("relay host: %v", err)
	}
	defer relay.Close()
	desktop, err := libp2p.New(host(libp2p.NoListenAddrs, libp2p.EnableRelay())...)
	if err != nil {
		t.Fatalf("desktop host: %v", err)
	}
	defer desktop.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	relayInfo := peer.AddrInfo{ID: relay.ID(), Addrs: relay.Addrs()}
	if err := desktop.Connect(ctx, relayInfo); err != nil {
		t.Fatalf("desktop to relay: %v", err)
	}
	if _, err := relayclient.Reserve(ctx, desktop, relayInfo); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	desktop.SetStreamHandler("/test/0.0.0", func(s network.Stream) {
		_, _ = s.Write([]byte("pong"))
		_ = s.Close()
	})

	relayAddr := relay.Addrs()[0].String() + "/p2p/" + relay.ID().String()
	cn, err := newClient(freshKey(t), psk, "testnet", []string{relayAddr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()
	if err := cn.connect(relayAddr + "/p2p-circuit/p2p/" + desktop.ID().String()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	cn.pause()

	start := time.Now()
	resp, err := cn.stream("/test/0.0.0", []byte("ping"))
	if err != nil {
		t.Fatalf("stream after %s: %v", time.Since(start), err)
	}
	if string(resp) != "pong" {
		t.Fatalf("expected pong, got %q", resp)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the stream waited %s for a direct connection", elapsed)
	}
}

// The node lists its paired devices publicly, so whatever a device announces
// lets anyone find where it is. Only the hole punching exchange may carry it.
func TestDeviceAddrsStayOutOfTheHost(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	bootstrap, err := libp2p.New(
		libp2p.NoTransports,
		libp2p.Transport(camouflage.NewCamouflageTransport),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.PrivateNetwork(psk),
		libp2p.Security(noise.ID, noise.New),
		libp2p.Muxer(yamux.ID, &muxer),
	)
	if err != nil {
		t.Fatalf("bootstrap host: %v", err)
	}
	defer bootstrap.Close()
	cn, err := newClient(freshKey(t), psk, "testnet", []string{bootstrap.Addrs()[0].String() + "/p2p/" + bootstrap.ID().String()})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()

	port := cn.listenPort(multiaddr.P_IP4)
	local := multiaddr.StringCast("/ip4/192.168.1.5/tcp/" + port)
	for _, tc := range []struct {
		name            string
		local, observed multiaddr.Multiaddr
	}{
		{"private address", local, multiaddr.StringCast("/ip4/10.0.0.7/tcp/5000")},
		{"another local port", multiaddr.StringCast("/ip4/192.168.1.5/tcp/1"), multiaddr.StringCast("/ip4/1.2.3.4/tcp/5000")},
		{"address of the relay", local, multiaddr.StringCast("/ip4/1.2.3.4/tcp/4001/p2p/" + bootstrap.ID().String() + "/p2p-circuit")},
	} {
		cn.storeObservedAddr(localConn{local: tc.local}, tc.observed)
		if got := cn.observedAddr.Load(); got != nil {
			t.Fatalf("%s must not be punched to, got %s", tc.name, *got)
		}
	}

	external := multiaddr.StringCast("/ip4/1.2.3.4/tcp/5000")
	cn.storeObservedAddr(localConn{local: local}, external)
	if !multiaddr.Contains(cn.punchAddrs(), external) {
		t.Fatalf("expected %s among the punch addresses, got %v", external, cn.punchAddrs())
	}
	cn.waitHolePunching()
	if !slices.Contains(cn.host.Mux().Protocols(), holepunch.Protocol) {
		t.Fatal("expected the device to serve hole punching")
	}
	if got := cn.host.Addrs(); len(got) != 0 {
		t.Fatalf("the device must announce no address, got %v", got)
	}
}

type localConn struct {
	network.Conn

	local multiaddr.Multiaddr
}

func (c localConn) LocalMultiaddr() multiaddr.Multiaddr { return c.local }

// The node may hold its slot on a relay the device was never told about; a
// bootstrap peer that knows the node still leads to it.
func TestConnectFindsNodeOnUnknownRelay(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	host := func(opts ...libp2p.Option) host.Host {
		h, err := libp2p.New(append([]libp2p.Option{
			libp2p.NoTransports,
			libp2p.Transport(camouflage.NewCamouflageTransport),
			libp2p.PrivateNetwork(psk),
			libp2p.Security(noise.ID, noise.New),
			libp2p.Muxer(yamux.ID, &muxer),
		}, opts...)...)
		if err != nil {
			t.Fatalf("host: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h
	}
	listen := libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0")
	bootstrap := host(listen)
	relay := host(listen, libp2p.EnableRelayService(), libp2p.ForceReachabilityPublic())
	desktop := host(libp2p.NoListenAddrs, libp2p.EnableRelay())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	table, err := dht.New(bootstrap, dht.Mode(dht.ModeServer), dht.ProtocolPrefix("/testnet"))
	if err != nil {
		t.Fatalf("dht: %v", err)
	}
	defer table.Close()
	relayInfo := peer.AddrInfo{ID: relay.ID(), Addrs: relay.Addrs()}
	if err := desktop.Connect(ctx, relayInfo); err != nil {
		t.Fatalf("desktop to relay: %v", err)
	}
	if _, err := relayclient.Reserve(ctx, desktop, relayInfo); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	circuit := multiaddr.StringCast(relay.Addrs()[0].String() + "/p2p/" + relay.ID().String() + "/p2p-circuit")
	bootstrap.Peerstore().AddAddr(desktop.ID(), circuit, time.Hour)

	bootstrapAddr := bootstrap.Addrs()[0].String() + "/p2p/" + bootstrap.ID().String()
	cn, err := newClient(freshKey(t), psk, "testnet", []string{bootstrapAddr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()

	if err := cn.connect(bootstrapAddr + "/p2p-circuit/p2p/" + desktop.ID().String()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !cn.isConnected() {
		t.Fatal("expected the node to be reached through the relay it is on")
	}
}

// The connection manager must never trim the paired node: once DHT peers
// push the client past its high-water mark, an untagged relayed connection
// to it was the first to go. A re-pair moves the protection to the new node
// and disconnect drops it.
func TestPairedNodeIsProtectedFromTrims(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	newPeer := func() (string, peer.ID) {
		h, err := libp2p.New(
			libp2p.NoTransports,
			libp2p.Transport(camouflage.NewCamouflageTransport),
			libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
			libp2p.PrivateNetwork(psk),
			libp2p.Security(noise.ID, noise.New),
			libp2p.Muxer(yamux.ID, &muxer),
		)
		if err != nil {
			t.Fatalf("host: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })
		return h.Addrs()[0].String() + "/p2p/" + h.ID().String(), h.ID()
	}
	bootstrapAddr, _ := newPeer()
	firstAddr, first := newPeer()
	secondAddr, second := newPeer()

	cn, err := newClient(freshKey(t), psk, "testnet", []string{bootstrapAddr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()
	cm := cn.host.ConnManager()

	if err := cn.connect(firstAddr); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !cm.IsProtected(first, pairedPeerTag) {
		t.Fatal("expected the paired node to be protected")
	}

	if err := cn.connect(secondAddr); err != nil {
		t.Fatalf("re-pair: %v", err)
	}
	if cm.IsProtected(first, pairedPeerTag) {
		t.Fatal("the previous paired node must lose its protection")
	}
	if !cm.IsProtected(second, pairedPeerTag) {
		t.Fatal("expected the new paired node to be protected")
	}

	if err := cn.disconnect(); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if cm.IsProtected(second, pairedPeerTag) {
		t.Fatal("disconnect must drop the protection")
	}
}

// Dials that failed while the phone had no network leave swarm dial backoff
// on the relay and the paired node. Once the network is back, a reconnect
// must dial again instead of failing on that backoff until the app restarts.
func TestReconnectIgnoresBackoffFromOutage(t *testing.T) {
	psk := freshPSK(t)
	muxer := *yamux.DefaultTransport // newClient tunes the shared default
	host := func(opts ...libp2p.Option) []libp2p.Option {
		return append([]libp2p.Option{
			libp2p.NoTransports,
			libp2p.Transport(camouflage.NewCamouflageTransport),
			libp2p.PrivateNetwork(psk),
			libp2p.Security(noise.ID, noise.New),
			libp2p.Muxer(yamux.ID, &muxer),
		}, opts...)
	}
	relay, err := libp2p.New(host(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)...)
	if err != nil {
		t.Fatalf("relay host: %v", err)
	}
	defer relay.Close()
	desktop, err := libp2p.New(host(libp2p.NoListenAddrs, libp2p.EnableRelay())...)
	if err != nil {
		t.Fatalf("desktop host: %v", err)
	}
	defer desktop.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	relayInfo := peer.AddrInfo{ID: relay.ID(), Addrs: relay.Addrs()}
	if err := desktop.Connect(ctx, relayInfo); err != nil {
		t.Fatalf("desktop to relay: %v", err)
	}
	if _, err := relayclient.Reserve(ctx, desktop, relayInfo); err != nil {
		t.Fatalf("reserve: %v", err)
	}

	relayAddr := relay.Addrs()[0].String() + "/p2p/" + relay.ID().String()
	circuitAddr := relayAddr + "/p2p-circuit/p2p/" + desktop.ID().String()
	cn, err := newClient(freshKey(t), psk, "testnet", []string{relayAddr})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	defer cn.close()
	if err := cn.connect(circuitAddr); err != nil {
		t.Fatalf("connect: %v", err)
	}

	cn.pause()
	backoff := cn.host.Network().(*swarm.Swarm).Backoff()
	for _, addr := range relay.Addrs() {
		backoff.AddBackoff(relay.ID(), addr)
	}
	for _, addr := range cn.host.Peerstore().Addrs(desktop.ID()) {
		backoff.AddBackoff(desktop.ID(), addr)
	}

	if err := cn.connect(circuitAddr); err != nil {
		t.Fatalf("reconnect after the outage: %v", err)
	}
	if !cn.isConnected() {
		t.Fatal("expected the paired node to be reachable again")
	}

	cn.pause()
	for _, addr := range relay.Addrs() {
		backoff.AddBackoff(relay.ID(), addr)
	}
	cn.resume()
	deadline := time.Now().Add(5 * time.Second)
	for !cn.isConnected() {
		if time.Now().After(deadline) {
			t.Fatal("resume did not reach the paired node again")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestClientNodeSign_VerifiesAgainstLibp2pPubKey ensures that a body signed by
// clientNode.sign verifies against the matching ed25519 public key the desktop
// side derives from the libp2p peer ID (see warpnet.FromIDToPubKey).
func TestClientNodeSign_VerifiesAgainstLibp2pPubKey(t *testing.T) {
	priv := freshKey(t)
	pk, err := crypto.UnmarshalEd25519PrivateKey(priv)
	if err != nil {
		t.Fatalf("UnmarshalEd25519PrivateKey: %v", err)
	}
	cn := &clientNode{privKey: pk}

	body := []byte(`{"hello":"world"}`)
	sigB64, err := cn.sign(body)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		t.Fatalf("base64 decode: %v", err)
	}
	pubRaw, err := pk.GetPublic().Raw()
	if err != nil {
		t.Fatalf("Raw: %v", err)
	}
	if !ed25519.Verify(pubRaw, body, sig) {
		t.Fatal("signature did not verify against ed25519 public key")
	}
}

func TestClientNodeSign_NoKey(t *testing.T) {
	cn := &clientNode{}
	if _, err := cn.sign([]byte("body")); err == nil {
		t.Fatal("expected error when private key not set")
	}
}

type stubDeadliner struct{ deadlines int }

func (s *stubDeadliner) SetReadDeadline(time.Time) error {
	s.deadlines++
	return nil
}

func TestReadResponse_ReadsWholeBody(t *testing.T) {
	deadliner := &stubDeadliner{}

	got, err := readResponse(strings.NewReader(`{"ok":true}`), deadliner)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if string(got) != `{"ok":true}` {
		t.Fatalf("unexpected response: %q", got)
	}
	if deadliner.deadlines == 0 {
		t.Fatal("expected a read deadline to be set")
	}
}

func TestReadResponse_StopsAtMaxSize(t *testing.T) {
	oversized := strings.NewReader(strings.Repeat("a", maxResponseSize+1))

	_, err := readResponse(oversized, &stubDeadliner{})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected an oversize error, got: %v", err)
	}
}

func TestLanFirstDialRanker(t *testing.T) {
	raw := []string{
		"/ip4/172.17.0.1/tcp/4001",
		"/ip4/192.168.1.138/tcp/4001",
		"/ip6/::1/tcp/4001",
		"/ip4/127.0.0.1/tcp/4001",
		"/ip4/95.164.7.11/tcp/4001",
		"/ip4/207.154.221.44/tcp/4001/p2p-circuit",
	}
	addrs := make([]multiaddr.Multiaddr, 0, len(raw))
	for _, s := range raw {
		addr, err := multiaddr.NewMultiaddr(s)
		if err != nil {
			t.Fatalf("multiaddr %q: %v", s, err)
		}
		addrs = append(addrs, addr)
	}

	for _, ranked := range lanFirstDialRanker(addrs) {
		isPrivate := manet.IsPrivateAddr(ranked.Addr) && !isRelayAddr(ranked.Addr)
		if isPrivate && ranked.Delay != 0 {
			t.Fatalf("%s is on the local network and must be dialled first, got %s", ranked.Addr, ranked.Delay)
		}
		if !isPrivate && ranked.Delay < lanHeadStart {
			t.Fatalf("%s must not outrun the local network, got %s", ranked.Addr, ranked.Delay)
		}
	}
}

func TestLanFirstDialRankerFallsBackToDefault(t *testing.T) {
	addr, err := multiaddr.NewMultiaddr("/ip4/95.164.7.11/tcp/4001")
	if err != nil {
		t.Fatalf("multiaddr: %v", err)
	}
	ranked := lanFirstDialRanker([]multiaddr.Multiaddr{addr})
	if len(ranked) != 1 || ranked[0].Delay != 0 {
		t.Fatalf("expected the only address dialled immediately, got %v", ranked)
	}
}
