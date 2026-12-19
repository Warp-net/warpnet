package dht

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/dht/external"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/require"
)

const errTestNotFound warpnet.WarpError = "not found"

type fakeInternal struct {
	info warpnet.WarpAddrInfo
	err  error
}

func (f *fakeInternal) StartRouting(warpnet.P2PNode) (warpnet.WarpPeerRouting, error) {
	return nil, nil
}
func (f *fakeInternal) BootstrapNodes() []warpnet.WarpAddrInfo { return nil }
func (f *fakeInternal) ClosestPeers() []warpnet.WarpPeerID     { return nil }
func (f *fakeInternal) FindProvidersAsync(context.Context, warpnet.WarpCID, int) <-chan warpnet.WarpAddrInfo {
	return nil
}
func (f *fakeInternal) FindPeer(context.Context, warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	return f.info, f.err
}
func (f *fakeInternal) Close() {}

type fakeExternal struct {
	mx      sync.Mutex
	peer    external.Peer
	err     error
	lookups int
	knocked []ed25519.PublicKey
}

func (f *fakeExternal) Start() error                              { return nil }
func (f *fakeExternal) FindPeers(context.Context) []external.Peer { return nil }
func (f *fakeExternal) Knocks(context.Context) []external.Peer    { return nil }
func (f *fakeExternal) Nodes() []byte                             { return nil }
func (f *fakeExternal) Close()                                    {}
func (f *fakeExternal) FindPeer(context.Context, ed25519.PublicKey) (external.Peer, error) {
	f.mx.Lock()
	defer f.mx.Unlock()
	f.lookups++
	return f.peer, f.err
}
func (f *fakeExternal) Knock(_ context.Context, key ed25519.PublicKey) error {
	f.mx.Lock()
	defer f.mx.Unlock()
	f.knocked = append(f.knocked, key)
	return nil
}

func (f *fakeExternal) knocks() int {
	f.mx.Lock()
	defer f.mx.Unlock()
	return len(f.knocked)
}

func newTestTable(t *testing.T, in *fakeInternal, ex *fakeExternal, cb func(warpnet.WarpAddrInfo)) *distributedHashTable {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &distributedHashTable{
		ctx:      ctx,
		cancel:   cancel,
		cfg:      dhtConfig{knockCallbacks: []func(warpnet.WarpAddrInfo){cb}},
		host:     h,
		internal: in,
		external: ex,
	}
}

func newPeer(t *testing.T, isPublic, isPunchable bool) (external.Peer, warpnet.WarpPeerID) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	return external.Peer{Key: pub, Addrs: []string{"/ip4/11.0.0.11/tcp/4001"}, IsPublic: isPublic, IsPunchable: isPunchable}, id
}

func TestFindPeerPrefersKad(t *testing.T) {
	_, id := newPeer(t, false, true)
	kadInfo := warpnet.WarpAddrInfo{ID: id}
	ex := &fakeExternal{}
	d := newTestTable(t, &fakeInternal{info: kadInfo}, ex, func(warpnet.WarpAddrInfo) {})

	info, err := d.FindPeer(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, kadInfo, info)
	require.Zero(t, ex.lookups)
}

func TestFindPeerReturnsPublicMainlinePeer(t *testing.T) {
	p, id := newPeer(t, true, true)
	ex := &fakeExternal{peer: p}
	d := newTestTable(t, &fakeInternal{err: errTestNotFound}, ex, func(warpnet.WarpAddrInfo) {})

	info, err := d.FindPeer(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, id, info.ID)
	require.Len(t, info.Addrs, 1)
	time.Sleep(100 * time.Millisecond)
	require.Zero(t, ex.knocks())
}

func TestFindPeerKnocksNATedMainlinePeer(t *testing.T) {
	p, id := newPeer(t, false, true)
	ex := &fakeExternal{peer: p}
	handed := make(chan warpnet.WarpAddrInfo, 1)
	d := newTestTable(t, &fakeInternal{err: errTestNotFound}, ex, func(info warpnet.WarpAddrInfo) { handed <- info })

	_, err := d.FindPeer(context.Background(), id)
	require.ErrorIs(t, err, errTestNotFound, "a NATed peer is left to the puncher, not to the caller's dial")

	select {
	case got := <-handed:
		require.Equal(t, id, got.ID)
	case <-time.After(5 * time.Second):
		t.Fatal("the knocked peer never reached the callbacks")
	}
	require.Eventually(t, func() bool { return ex.knocks() == 1 }, 5*time.Second, 10*time.Millisecond)
}

func TestKnockHandsThePeerOverBeforeWriting(t *testing.T) {
	p, id := newPeer(t, false, true)
	ex := &fakeExternal{peer: p}
	knocksAtCallback := make(chan int, 1)
	d := newTestTable(t, &fakeInternal{err: errTestNotFound}, ex, func(warpnet.WarpAddrInfo) { knocksAtCallback <- ex.knocks() })

	_, _ = d.FindPeer(context.Background(), id)
	select {
	case n := <-knocksAtCallback:
		require.Zero(t, n, "the knock carries the addresses the callbacks leave on the host")
	case <-time.After(5 * time.Second):
		t.Fatal("the knocked peer never reached the callbacks")
	}
	require.Eventually(t, func() bool { return ex.knocks() == 1 }, 5*time.Second, 10*time.Millisecond)
}

func TestFindPeerSkipsKnockForUnpunchablePeer(t *testing.T) {
	p, id := newPeer(t, false, false)
	ex := &fakeExternal{peer: p}
	d := newTestTable(t, &fakeInternal{err: errTestNotFound}, ex, func(warpnet.WarpAddrInfo) {})

	_, err := d.FindPeer(context.Background(), id)
	require.ErrorIs(t, err, errTestNotFound)
	time.Sleep(100 * time.Millisecond)
	require.Zero(t, ex.knocks())
}

func TestFindPeerReturnsKadErrorWhenMainlineMisses(t *testing.T) {
	_, id := newPeer(t, false, true)
	d := newTestTable(t, &fakeInternal{err: errTestNotFound}, &fakeExternal{err: errTestNotFound}, func(warpnet.WarpAddrInfo) {})

	_, err := d.FindPeer(context.Background(), id)
	require.ErrorIs(t, err, errTestNotFound)
}

func TestConvertPeersDropsUnpunchableAndSelf(t *testing.T) {
	punchable, id := newPeer(t, false, true)
	hopeless, _ := newPeer(t, false, false)
	d := newTestTable(t, &fakeInternal{}, &fakeExternal{}, func(warpnet.WarpAddrInfo) {})
	selfKey := warpnet.FromIDToPubKey(d.host.ID())
	self := external.Peer{Key: selfKey, Addrs: punchable.Addrs, IsPunchable: true}

	infos := d.convertPeers([]external.Peer{punchable, hopeless, self})
	require.Len(t, infos, 1)
	require.Equal(t, id, infos[0].ID)
}

func TestStartRoutingWithoutCallbacksSkipsMainline(t *testing.T) {
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })

	d := NewDHTable(context.Background(), Network("test"))
	d.internal = &fakeInternal{}
	t.Cleanup(d.Close)

	_, err = d.StartRouting(h)
	require.NoError(t, err)
	require.Nil(t, d.external)
}
