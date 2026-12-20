package holepunch

import (
	"context"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/require"
)

type loopbackNode struct {
	host warpnet.P2PNode
}

func (n loopbackNode) Node() warpnet.P2PNode {
	return n.host
}

func (loopbackNode) AddrObserver() AddrObserver {
	return nil
}

func newLoopbackHost(t *testing.T) warpnet.P2PNode {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestHolePuncherConnectsPeerQueuedBeforeRun(t *testing.T) {
	a, b := newLoopbackHost(t), newLoopbackHost(t)
	puncher := NewHolePuncher(context.Background())
	puncher.HolePunchHandler(warpnet.WarpAddrInfo{ID: b.ID(), Addrs: b.Addrs()})
	puncher.Run(loopbackNode{a})
	t.Cleanup(puncher.Close)

	require.Eventually(t, func() bool { return warpnet.IsDirectlyConnected(a.Network(), b.ID()) }, 10*time.Second, 50*time.Millisecond)
}

func TestHolePuncherSkipsSelf(t *testing.T) {
	a := newLoopbackHost(t)
	puncher := NewHolePuncher(context.Background())
	puncher.host = a

	puncher.punch(punchRequest{info: warpnet.WarpAddrInfo{ID: a.ID(), Addrs: a.Addrs()}, dialing: make(chan struct{})})
	require.Empty(t, a.Network().Peers())
}

func TestHolePuncherDropsPeersAfterClose(t *testing.T) {
	puncher := NewHolePuncher(context.Background())
	puncher.Close()
	puncher.Close()
	puncher.HolePunchHandler(warpnet.WarpAddrInfo{ID: "peer"})
	require.Empty(t, puncher.punchChan)
}
