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

package dht

import (
	"context"

	"github.com/Warp-net/warpnet/core/warpnet"
)

type dhtConfig struct {
	store                         RoutingStorer
	ratings                       PeersRatings
	addCallbacks, removeCallbacks []func(info warpnet.WarpPeerID)
	knockCallbacks                []func(info warpnet.WarpAddrInfo)
	bootstrapNodes                []warpnet.WarpAddrInfo
	network                       string
	externalBootstrap             []string
	predict                       func(ctx context.Context, nodes []string) []string
}
type Option func(*dhtConfig)

type PeersRatings interface {
	IsAllowedInDHT(peerID warpnet.WarpPeerID) bool
}

func Ratings(ratings PeersRatings) Option {
	return func(c *dhtConfig) {
		c.ratings = ratings
	}
}

func RoutingStore(store RoutingStorer) Option {
	return func(c *dhtConfig) {
		c.store = store
	}
}

func RemovePeerCallbacks(cbs ...func(warpnet.WarpPeerID)) Option {
	return func(c *dhtConfig) {
		c.removeCallbacks = cbs
	}
}

func KnockCallbacks(cbs ...func(info warpnet.WarpAddrInfo)) Option {
	return func(c *dhtConfig) {
		c.knockCallbacks = cbs
	}
}

func AddPeerCallbacks(cbs ...func(id warpnet.WarpPeerID)) Option {
	return func(c *dhtConfig) {
		c.addCallbacks = cbs
	}
}

func BootstrapNodes(nodes ...warpnet.WarpAddrInfo) Option {
	return func(c *dhtConfig) {
		c.bootstrapNodes = nodes
	}
}

func Network(network string) Option {
	return func(c *dhtConfig) {
		c.network = network
	}
}

func ExternalBootstrap(hostPorts ...string) Option {
	return func(c *dhtConfig) {
		c.externalBootstrap = hostPorts
	}
}

// Predict lets knocks of a node behind a symmetric NAT carry the forecast of
// its next mapping; see external.Predict.
func Predict(predict func(ctx context.Context, nodes []string) []string) Option {
	return func(c *dhtConfig) {
		c.predict = predict
	}
}
