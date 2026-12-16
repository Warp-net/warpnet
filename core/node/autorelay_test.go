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
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/require"
)

func TestNewAutoRelayOptionDropsSelf(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")
	other := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")

	opt := NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: self}, {ID: other}}, self, nil)
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, opt, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer n.StopNode()

	require.NotEmpty(t, n.Node().ID().String())
}

func TestNewAutoRelayOptionEmptyListIsInert(t *testing.T) {
	self := warpnet.FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")

	opt := NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: self}}, self, nil)
	n, err := NewWarpNode(t.Context(), nil, ratelimit.Settings{}, opt, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	defer n.StopNode()
}

func TestNewAutoRelayOptionReservesOnFoundRelay(t *testing.T) {
	unreachable := warpnet.FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")
	found := make(chan warpnet.WarpPeerID, 2)
	natted, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.ForceReachabilityPrivate(),
		NewAutoRelayOption([]warpnet.WarpAddrInfo{{ID: unreachable}}, "", found),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = natted.Close() })

	member, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = member.Close() })
	relay, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })

	for _, h := range []warpnet.P2PNode{member, relay} {
		require.NoError(t, natted.Connect(t.Context(), peer.AddrInfo{ID: h.ID(), Addrs: h.Addrs()}))
		found <- h.ID()
	}

	require.Eventually(t, func() bool {
		return natted.ConnManager().IsProtected(relay.ID(), "autorelay")
	}, 30*time.Second, 100*time.Millisecond)
	require.False(t, natted.ConnManager().IsProtected(member.ID(), "autorelay"))
}
