/*

Warpnet - Decentralized Social Network
Copyright (C) 2026 Vadim Filin, https://github.com/Warp-net,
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

package external

import (
	"context"
	"net"
)

type config struct {
	network   string
	bootstrap []string
	nodes     []byte
	addrs     func(externalIP net.IP) []string
	predict   func(ctx context.Context, nodes []string) []string
}

type Option func(*config)

func Network(network string) Option {
	return func(c *config) {
		c.network = network
	}
}

func Bootstrap(hostPorts ...string) Option {
	return func(c *config) {
		c.bootstrap = hostPorts
	}
}

func Nodes(nodes []byte) Option {
	return func(c *config) {
		c.nodes = nodes
	}
}

func Addrs(addrs func(externalIP net.IP) []string) Option {
	return func(c *config) {
		c.addrs = addrs
	}
}

// Predict forecasts the addresses a symmetric NAT maps the next connection to,
// probing the given DHT nodes. Knocks carry them, and a knock received is
// answered with one.
func Predict(predict func(ctx context.Context, nodes []string) []string) Option {
	return func(c *config) {
		c.predict = predict
	}
}
