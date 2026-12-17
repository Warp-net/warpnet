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

package mainline

import (
	"context"
	"fmt"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/network"
)

const (
	initiatorWindow   = 90 * time.Second
	responderWindow   = 60 * time.Second
	punchInterval     = 2 * time.Second
	directDialTimeout = 5 * time.Second
	punchReason       = "mainline-punch"
)

func (m *Mainline) punch(ctx context.Context, info warpnet.WarpAddrInfo, remoteNAT natType, window time.Duration) error {
	m.mx.Lock()
	host := m.host
	m.mx.Unlock()

	m.trace(traceRow{event: eventPunchStart, remote: info.ID.String(), remoteNAT: remoteNAT, result: "ok", detail: fmt.Sprint(info.Addrs)})
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()

	isClient := host.ID() < info.ID
	attempts := 0
	var lastErr error
	for {
		if isDirectlyConnected(host, info.ID) {
			m.trace(traceRow{
				event: eventPunchEnd, remote: info.ID.String(), remoteNAT: remoteNAT,
				duration: time.Since(start), result: "ok", detail: fmt.Sprintf("attempts=%d", attempts),
			})
			return nil
		}
		attemptStart := time.Now()
		if len(info.Addrs) > 0 {
			attempts++
			dialCtx := network.WithForceDirectDial(ctx, punchReason)
			if attempts%2 == 1 {
				dialCtx = network.WithSimultaneousConnect(dialCtx, isClient, punchReason)
			}
			dialCtx = network.WithDialPeerTimeout(dialCtx, punchInterval)
			_, lastErr = host.Network().DialPeer(dialCtx, info.ID)
		}
		select {
		case <-ctx.Done():
			m.trace(traceRow{
				event: eventPunchEnd, remote: info.ID.String(), remoteNAT: remoteNAT,
				duration: time.Since(start), result: "failed", detail: fmt.Sprintf("attempts=%d last=%v", attempts, lastErr),
			})
			return fmt.Errorf("mainline: punch %s: %w", info.ID, ctx.Err())
		case <-time.After(punchInterval - time.Since(attemptStart)):
		}
	}
}

func dialDirect(ctx context.Context, host warpnet.P2PNode, id warpnet.WarpPeerID, timeout time.Duration) error {
	ctx = network.WithForceDirectDial(ctx, punchReason)
	ctx = network.WithDialPeerTimeout(ctx, timeout)
	_, err := host.Network().DialPeer(ctx, id)
	return err
}

func isDirectlyConnected(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited && !warpnet.IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}
