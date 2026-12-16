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
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/event"
	circuitproto "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
	log "github.com/sirupsen/logrus"
)

type Blocklister interface {
	IsBlocklisted(peerId string) bool
}

const (
	blocklistSweepInterval = 10 * time.Second
	relaySourceWindow      = 5 * time.Minute
)

func NewBlocklistOption(blocklist Blocklister) warpnet.WarpOption {
	return newBlocklistOption(blocklist, blocklistSweepInterval)
}

func newBlocklistOption(blocklist Blocklister, sweepInterval time.Duration) warpnet.WarpOption {
	g := &blocklistGater{blocklist: blocklist}
	return warpnet.NewChainOption(
		warpnet.NewConnectionGaterOption(g),
		warpnet.NewEventBusInvokeOption(func(bus warpnet.WarpEventBus) {
			emitter, err := bus.Emitter(new(warpnet.EvtReservationRefused))
			if err != nil {
				log.Errorf("node: blocklist: reservation refusal emitter: %v", err)
				return
			}
			g.emitter = emitter
		}),
		warpnet.NewSwarmInvokeOption(func(lc warpnet.WarpLifecycle, s *warpnet.Swarm) {
			s.Notify(&warpnet.WarpNotifyBundle{ConnectedF: g.closeBlocked})
			stop := make(chan struct{})
			lc.Append(warpnet.WarpHook{
				OnStart: func(context.Context) error {
					go g.sweepBlocked(s, sweepInterval, stop)
					return nil
				},
				OnStop: func(context.Context) error {
					close(stop)
					return nil
				},
			})
		}),
	)
}

func NewAutoRelayOption(static []warpnet.WarpAddrInfo, currentNodeID warpnet.WarpPeerID) warpnet.WarpOption {
	s := &relaySource{static: static}
	return warpnet.NewChainOption(
		warpnet.NewEventBusInvokeOption(s.setEventBus),
		warpnet.NewSwarmInvokeOption(s.setPeerstore),
		warpnet.EnableAutoRelayWithPeerSource(s.peers, static, currentNodeID),
	)
}

type blocklistGater struct {
	blocklist Blocklister
	emitter   warpnet.WarpEmitter
}

func (g *blocklistGater) InterceptPeerDial(id warpnet.WarpPeerID) bool {
	return !g.blocklist.IsBlocklisted(id.String())
}

func (g *blocklistGater) InterceptAddrDial(id warpnet.WarpPeerID, _ warpnet.WarpAddress) bool {
	return g.InterceptPeerDial(id)
}

func (g *blocklistGater) InterceptAccept(warpnet.WarpConnMultiaddrs) bool {
	return true
}

func (g *blocklistGater) InterceptSecured(dir warpnet.WarpDirection, id warpnet.WarpPeerID, addrs warpnet.WarpConnMultiaddrs) bool {
	if g.InterceptPeerDial(id) {
		return true
	}
	if dir != warpnet.DirInbound || g.emitter == nil {
		return false
	}
	relayNodeId, ok := findRelayNodeId(addrs.RemoteMultiaddr())
	if !ok {
		return false
	}
	go func() {
		_ = g.emitter.Emit(warpnet.EvtReservationRefused{RelayNodeId: relayNodeId, PeerId: id})
	}()
	return false
}

func (g *blocklistGater) InterceptUpgraded(c warpnet.WarpConn) (bool, warpnet.WarpDisconnectReason) {
	return g.InterceptPeerDial(c.RemotePeer()), 0
}

func (g *blocklistGater) closeBlocked(_ warpnet.WarpNetwork, c warpnet.WarpConn) {
	if g.InterceptPeerDial(c.RemotePeer()) {
		return
	}
	go func() { _ = c.Close() }()
}

func (g *blocklistGater) sweepBlocked(s *warpnet.Swarm, interval time.Duration, stop <-chan struct{}) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			for _, id := range s.Peers() {
				if g.InterceptPeerDial(id) {
					continue
				}
				_ = s.ClosePeer(id)
				s.Peerstore().RemovePeer(id)
				s.Peerstore().ClearAddrs(id)
			}
		}
	}
}

func findRelayNodeId(addr warpnet.WarpAddress) (warpnet.WarpPeerID, bool) {
	var relayNodeId warpnet.WarpPeerID
	for _, c := range addr {
		switch c.Code() {
		case warpnet.P_P2P:
			relayNodeId = warpnet.FromBytesToPeerID(c.RawValue())
		case warpnet.P_CIRCUIT:
			return relayNodeId, relayNodeId != ""
		}
	}
	return "", false
}

type relaySource struct {
	static    []warpnet.WarpAddrInfo
	bus       warpnet.WarpEventBus
	peerstore warpnet.WarpPeerstore
}

func (s *relaySource) setEventBus(bus warpnet.WarpEventBus) {
	s.bus = bus
}

func (s *relaySource) setPeerstore(_ warpnet.WarpLifecycle, sw *warpnet.Swarm) {
	s.peerstore = sw.Peerstore()
}

func (s *relaySource) peers(ctx context.Context, _ int) <-chan warpnet.WarpAddrInfo {
	relays := make(chan warpnet.WarpAddrInfo)
	sub, err := s.bus.Subscribe(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		log.Errorf("node: relay source: subscribe: %v", err)
		close(relays)
		return relays
	}
	go s.stream(ctx, sub, relays)
	return relays
}

func (s *relaySource) stream(ctx context.Context, sub event.Subscription, relays chan<- warpnet.WarpAddrInfo) {
	defer close(relays)
	defer sub.Close() //nolint:errcheck

	ctx, cancel := context.WithTimeout(ctx, relaySourceWindow)
	defer cancel()

	queue := slices.Clone(s.static)
	for _, id := range s.peerstore.PeersWithAddrs() {
		if s.isRelay(id) {
			queue = append(queue, s.peerstore.PeerInfo(id))
		}
	}

	for {
		var out chan<- warpnet.WarpAddrInfo
		var next warpnet.WarpAddrInfo
		if len(queue) > 0 {
			out, next = relays, queue[0]
		}
		select {
		case out <- next:
			queue = queue[1:]
		case e, ok := <-sub.Out():
			if !ok {
				return
			}
			if id := e.(event.EvtPeerIdentificationCompleted).Peer; s.isRelay(id) {
				queue = append(queue, s.peerstore.PeerInfo(id))
			}
		case <-ctx.Done():
			return
		}
	}
}

func (s *relaySource) isRelay(id warpnet.WarpPeerID) bool {
	protos, err := s.peerstore.SupportsProtocols(id, circuitproto.ProtoIDv2Hop)
	return err == nil && len(protos) != 0
}
