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

package dht

import (
	"context"
	"net/netip"

	"github.com/Warp-net/warpnet/core/dht/external"
)

// AddrObserver asks Mainline nodes which address a request comes from.
type AddrObserver interface {
	Targets(n int) []string
	ObserveAddr(ctx context.Context, target string) (local, observed netip.AddrPort, err error)
}

// NewAddrObserver starts from the Mainline bootstrap nodes, the global ones if none.
func NewAddrObserver(bootstrap ...string) AddrObserver {
	return external.NewAddrObserver(bootstrap...)
}
