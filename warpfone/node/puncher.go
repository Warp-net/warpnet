//go:build mobile

package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// punchReadyWait bounds the wait for the hole punching service before the
// paired node is dialled: that node punches once and never again.
const punchReadyWait = 2 * time.Second

// holePuncher runs libp2p's hole punching with the device's own address list.
// The built-in setup finds no address on Android 11+, which hides the network
// interfaces, and shares what it finds with every peer.
type holePuncher struct {
	ctx          context.Context
	cancel       context.CancelFunc
	host         host.Host
	service      io.Closer
	observedAddr atomic.Pointer[multiaddr.Multiaddr]
}

func newHolePuncher(ctx context.Context, h host.Host) (*holePuncher, error) {
	identifier, ok := h.(interface{ IDService() identify.IDService })
	if !ok {
		return nil, errors.New("host has no identify service")
	}
	sub, err := h.EventBus().Subscribe(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		return nil, err
	}
	p := &holePuncher{host: h}
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.service, err = holepunch.NewService(h, identifier.IDService(), p.addrs)
	if err != nil {
		p.cancel()
		_ = sub.Close()
		return nil, err
	}
	go p.trackObservedAddr(sub)
	return p, nil
}

func (p *holePuncher) waitReady() {
	ctx, cancel := context.WithTimeout(p.ctx, punchReadyWait)
	defer cancel()
	for !slices.Contains(p.host.Mux().Protocols(), holepunch.Protocol) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (p *holePuncher) Close() error {
	p.cancel()
	return p.service.Close()
}

func (p *holePuncher) trackObservedAddr(sub event.Subscription) {
	defer func() { _ = sub.Close() }()
	for {
		select {
		case <-p.ctx.Done():
			return
		case ev := <-sub.Out():
			if identified, ok := ev.(event.EvtPeerIdentificationCompleted); ok {
				p.storeObservedAddr(identified.Conn, identified.ObservedAddr)
			}
		}
	}
}

// storeObservedAddr keeps the external IPv4 address of the listen port. The
// last one wins: it belongs to the network the device is on now.
func (p *holePuncher) storeObservedAddr(conn network.Conn, observed multiaddr.Multiaddr) {
	if conn == nil || observed == nil || isRelayAddr(observed) || !manet.IsPublicAddr(observed) {
		return
	}
	if _, err := observed.ValueForProtocol(multiaddr.P_IP4); err != nil {
		return
	}
	port, err := conn.LocalMultiaddr().ValueForProtocol(multiaddr.P_TCP)
	if err != nil || port != p.listenPort(multiaddr.P_IP4) {
		return
	}
	p.observedAddr.Store(&observed)
}

func (p *holePuncher) addrs() []multiaddr.Multiaddr {
	var addrs []multiaddr.Multiaddr
	if observed := p.observedAddr.Load(); observed != nil {
		addrs = append(addrs, *observed)
	}
	if addr := p.publicIPv6Addr(); addr != nil {
		addrs = append(addrs, addr)
	}
	return addrs
}

// publicIPv6Addr asks the routing table for the device's own IPv6 address;
// connecting a UDP socket sends no packet.
func (p *holePuncher) publicIPv6Addr() multiaddr.Multiaddr {
	port := p.listenPort(multiaddr.P_IP6)
	if port == "" {
		return nil
	}
	conn, err := (&net.Dialer{}).DialContext(p.ctx, "udp6", "[2000::1]:9")
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return nil
	}
	addr, err := multiaddr.NewMultiaddr(fmt.Sprintf("/ip6/%s/tcp/%s", local.IP, port))
	if err != nil || !manet.IsPublicAddr(addr) {
		return nil
	}
	return addr
}

func (p *holePuncher) listenPort(ipProtocol int) string {
	for _, addr := range p.host.Network().ListenAddresses() {
		if _, err := addr.ValueForProtocol(ipProtocol); err != nil {
			continue
		}
		if port, err := addr.ValueForProtocol(multiaddr.P_TCP); err == nil {
			return port
		}
	}
	return ""
}
