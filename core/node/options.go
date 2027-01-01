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
	log "github.com/sirupsen/logrus"
)

type Blocklister interface {
	IsBlocklisted(peerId []byte) bool
}

const blocklistSweepInterval = 10 * time.Second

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
			s.Notify(&warpnet.WarpNotifyBundle{ConnectedF: g.closeBlocked, DisconnectedF: g.forgetBlocked})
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
		warpnet.NewNodeInvokeOption(s.setNode),
		warpnet.EnableAutoRelayWithPeerSource(s.peers, static, currentNodeID),
	)
}

type blocklistGater struct {
	blocklist Blocklister
	emitter   warpnet.WarpEmitter
}

func (g *blocklistGater) InterceptPeerDial(id warpnet.WarpPeerID) bool {
	return !g.blocklist.IsBlocklisted([]byte(id))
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

// forgetBlocked wipes a blocked peer once its connection is gone. Identify's
// own Disconnected writes the addresses back, so clearing them right after
// ClosePeer loses the race; Disconnected handlers run one after another.
func (g *blocklistGater) forgetBlocked(n warpnet.WarpNetwork, c warpnet.WarpConn) {
	id := c.RemotePeer()
	if g.InterceptPeerDial(id) {
		return
	}
	n.Peerstore().RemovePeer(id)
	n.Peerstore().ClearAddrs(id)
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
	static []warpnet.WarpAddrInfo
	node   warpnet.P2PNode
	// isStaticTried is set once a query found no slot on the static relays
	isStaticTried bool
}

func (s *relaySource) setNode(n warpnet.P2PNode) {
	s.node = n
}

// peers offers the static relays alone while the node holds a slot on one of
// them and on the first query after it lost the last. Autorelay never trades a
// slot for a better one: when the network changes, LAN peers stay connected and
// would take every slot, though nobody outside the LAN can use them.
func (s *relaySource) peers(context.Context, int) <-chan warpnet.WarpAddrInfo {
	known := slices.Clone(s.static)
	isReserved := slices.ContainsFunc(s.node.Addrs(), s.isStaticCircuit)
	if !isReserved && s.isStaticTried {
		known = append(known, s.publicRelays()...)
	}
	s.isStaticTried = !isReserved

	relays := make(chan warpnet.WarpAddrInfo, len(known))
	for _, info := range known {
		relays <- info
	}
	close(relays)
	return relays
}

func (s *relaySource) isStaticCircuit(addr warpnet.WarpAddress) bool {
	id, ok := findRelayNodeId(addr)
	return ok && slices.ContainsFunc(s.static, func(info warpnet.WarpAddrInfo) bool { return info.ID == id })
}

// isKnownNotPublic reads the priority discovery gave a connected peer for the
// reachability it reports: a node behind a NAT advertises a public address too.
func (s *relaySource) isKnownNotPublic(id warpnet.WarpPeerID) bool {
	info := s.node.ConnManager().GetTagInfo(id)
	if info == nil {
		return false
	}
	priority, ok := info.Tags[reachabilityTag]
	return ok && priority < publicPriority
}

func (s *relaySource) publicRelays() (relays []warpnet.WarpAddrInfo) {
	ps := s.node.Peerstore()
	for _, id := range ps.PeersWithAddrs() {
		protos, err := ps.GetProtocols(id)
		if err != nil || !warpnet.IsRelay(protos) {
			continue
		}
		if s.isKnownNotPublic(id) {
			continue
		}
		info := ps.PeerInfo(id)
		if slices.ContainsFunc(info.Addrs, func(a warpnet.WarpAddress) bool {
			return warpnet.IsPublicMultiAddress(a) && !warpnet.IsRelayMultiaddress(a)
		}) {
			relays = append(relays, info)
		}
	}
	return relays
}
