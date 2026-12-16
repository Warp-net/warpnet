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
	circuitproto "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/proto"
)

const relaySourceWindow = 5 * time.Minute

type relaySource struct {
	static    []warpnet.WarpAddrInfo
	found     <-chan warpnet.WarpPeerID
	peerstore warpnet.WarpPeerstore
}

func NewAutoRelayOption(
	static []warpnet.WarpAddrInfo, currentNodeID warpnet.WarpPeerID, found <-chan warpnet.WarpPeerID,
) warpnet.WarpOption {
	s := &relaySource{static: static, found: found}
	return warpnet.NewChainOption(
		warpnet.NewSwarmInvokeOption(s.setPeerstore),
		warpnet.EnableAutoRelayWithPeerSource(s.peers, static, currentNodeID),
	)
}

func (s *relaySource) setPeerstore(_ warpnet.WarpLifecycle, sw *warpnet.Swarm) {
	s.peerstore = sw.Peerstore()
}

func (s *relaySource) peers(ctx context.Context, _ int) <-chan warpnet.WarpAddrInfo {
	relays := make(chan warpnet.WarpAddrInfo)
	go s.stream(ctx, relays)
	return relays
}

func (s *relaySource) stream(ctx context.Context, relays chan<- warpnet.WarpAddrInfo) {
	defer close(relays)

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
		case id := <-s.found:
			if s.isRelay(id) {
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
