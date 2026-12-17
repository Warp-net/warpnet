package holepunch

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/require"
)

type fakeRendezvous struct {
	mx     sync.Mutex
	board  []warpnet.WarpAddrInfo
	knocks []warpnet.WarpAddrInfo
}

func (r *fakeRendezvous) FindPeers(context.Context) []warpnet.WarpAddrInfo {
	r.mx.Lock()
	defer r.mx.Unlock()
	return r.board
}

func (r *fakeRendezvous) FindPeer(context.Context, warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error) {
	return warpnet.WarpAddrInfo{}, warpnet.WarpError("not found")
}

func (r *fakeRendezvous) Knock(context.Context, warpnet.WarpPeerID) error {
	return nil
}

func (r *fakeRendezvous) Knocks(context.Context) []warpnet.WarpAddrInfo {
	r.mx.Lock()
	defer r.mx.Unlock()
	knocks := r.knocks
	r.knocks = nil
	return knocks
}

func newLoopbackHost(t *testing.T) warpnet.P2PNode {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestHolePuncherConnectsBoardPeer(t *testing.T) {
	a, b := newLoopbackHost(t), newLoopbackHost(t)
	rendezvous := &fakeRendezvous{board: []warpnet.WarpAddrInfo{{ID: b.ID(), Addrs: b.Addrs()}}}

	puncher := NewHolePuncher(context.Background(), rendezvous)
	puncher.Start(a)
	t.Cleanup(puncher.Close)

	require.Eventually(t, func() bool { return isDirectlyConnected(a, b.ID()) }, 10*time.Second, 50*time.Millisecond)
}

func TestHolePuncherAnswersKnock(t *testing.T) {
	a, b := newLoopbackHost(t), newLoopbackHost(t)
	rendezvous := &fakeRendezvous{knocks: []warpnet.WarpAddrInfo{{ID: b.ID(), Addrs: b.Addrs()}}}

	puncher := NewHolePuncher(context.Background(), rendezvous)
	puncher.Start(a)
	t.Cleanup(puncher.Close)

	require.Eventually(t, func() bool { return isDirectlyConnected(a, b.ID()) }, 10*time.Second, 50*time.Millisecond)
}

func TestHolePuncherSkipsSelf(t *testing.T) {
	a := newLoopbackHost(t)
	puncher := NewHolePuncher(context.Background(), &fakeRendezvous{})
	puncher.host = a

	puncher.punch(warpnet.WarpAddrInfo{ID: a.ID(), Addrs: a.Addrs()}, true)
	require.Empty(t, a.Network().Peers())
}
