//go:build mobile

package node

import (
	"context"
	"slices"
	"testing"

	camouflage "github.com/Warp-net/libp2p-camouflage-transport"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/multiformats/go-multiaddr"
)

type localConn struct {
	network.Conn

	local multiaddr.Multiaddr
}

func (c localConn) LocalMultiaddr() multiaddr.Multiaddr { return c.local }

func TestHolePuncherOffersTheExternalAddr(t *testing.T) {
	h, err := libp2p.New(
		libp2p.NoTransports,
		libp2p.Transport(camouflage.NewCamouflageTransport),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.Security(noise.ID, noise.New),
	)
	if err != nil {
		t.Fatalf("host: %v", err)
	}
	defer h.Close()
	p, err := newHolePuncher(context.Background(), h)
	if err != nil {
		t.Fatalf("newHolePuncher: %v", err)
	}
	defer p.Close()

	local := multiaddr.StringCast("/ip4/192.168.1.5/tcp/" + p.listenPort(multiaddr.P_IP4))
	for _, tc := range []struct {
		name            string
		local, observed multiaddr.Multiaddr
	}{
		{"private address", local, multiaddr.StringCast("/ip4/10.0.0.7/tcp/5000")},
		{"another local port", multiaddr.StringCast("/ip4/192.168.1.5/tcp/1"), multiaddr.StringCast("/ip4/1.2.3.4/tcp/5000")},
		{"address of the relay", local, multiaddr.StringCast("/ip4/1.2.3.4/tcp/4001/p2p/" + h.ID().String() + "/p2p-circuit")},
	} {
		p.storeObservedAddr(localConn{local: tc.local}, tc.observed)
		if got := p.observedAddr.Load(); got != nil {
			t.Fatalf("%s must not be punched to, got %s", tc.name, *got)
		}
	}

	external := multiaddr.StringCast("/ip4/1.2.3.4/tcp/5000")
	p.storeObservedAddr(localConn{local: local}, external)
	if !multiaddr.Contains(p.addrs(), external) {
		t.Fatalf("expected %s among the punch addresses, got %v", external, p.addrs())
	}
	p.waitReady()
	if !slices.Contains(h.Mux().Protocols(), holepunch.Protocol) {
		t.Fatal("expected the device to serve hole punching")
	}
}
