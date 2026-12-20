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
	"crypto/rand"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	observeTimeout   = 2 * time.Second
	maxReplySize     = 1500
	maxAddrObservers = 64
	transactionLen   = 2

	errNoReplyAddr = mainlineError("the reply carries no address")
)

// AddrObserver asks Mainline nodes which address a request comes from (BEP 42).
// Every ObservedAddr sends from a socket of its own; the nodes a reply names become
// targets too.
type AddrObserver struct {
	mx    sync.Mutex
	nodes []string
}

// NewAddrObserver starts from the bootstrap nodes, the global ones if none.
func NewAddrObserver(bootstrap ...string) *AddrObserver {
	if len(bootstrap) == 0 {
		bootstrap = btdht.DefaultGlobalBootstrapHostPorts
	}
	return &AddrObserver{nodes: slices.Clone(bootstrap)}
}

// Targets is up to n known nodes in random order.
func (r *AddrObserver) Targets(n int) []string {
	r.mx.Lock()
	targets := slices.Clone(r.nodes)
	r.mx.Unlock()
	mrand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] }) //nolint:gosec // target order, not crypto
	return targets[:min(n, len(targets))]
}

// ObservedAddr returns the local address it sent from and the address target saw.
func (r *AddrObserver) ObservedAddr(ctx context.Context, target string) (local, observed netip.AddrPort, err error) {
	raddr, err := net.ResolveUDPAddr("udp4", target)
	if err != nil {
		return local, observed, err
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return local, observed, err
	}
	defer func() { _ = conn.Close() }()
	local = conn.LocalAddr().(*net.UDPAddr).AddrPort()

	deadline := time.Now().Add(observeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	var id, find krpc.ID
	_, _ = rand.Read(id[:])
	_, _ = rand.Read(find[:])
	txn := make([]byte, transactionLen)
	_, _ = rand.Read(txn)
	query, err := bencode.Marshal(krpc.Msg{
		T: string(txn), Y: krpc.YQuery, Q: "find_node", A: &krpc.MsgArgs{ID: id, Target: find},
	})
	if err != nil {
		return local, observed, err
	}
	if _, err := conn.WriteToUDP(query, raddr); err != nil {
		return local, observed, err
	}

	buf := make([]byte, maxReplySize)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return local, observed, err
		}
		if !from.IP.Equal(raddr.IP) || from.Port != raddr.Port {
			continue
		}
		var reply krpc.Msg
		if bencode.Unmarshal(buf[:n], &reply) != nil || reply.T != string(txn) {
			continue
		}
		if reply.R != nil {
			r.addTargets(reply.R.Nodes)
		}
		ip, ok := netip.AddrFromSlice(reply.IP.IP)
		if !ok || reply.IP.Port == 0 {
			return local, observed, errNoReplyAddr
		}
		return local, netip.AddrPortFrom(ip.Unmap(), uint16(reply.IP.Port)), nil //#nosec G115 -- a UDP port
	}
}

func (r *AddrObserver) addTargets(nodes krpc.CompactIPv4NodeInfo) {
	r.mx.Lock()
	defer r.mx.Unlock()
	for _, n := range nodes {
		if len(r.nodes) >= maxAddrObservers {
			return
		}
		addr := n.Addr.String()
		if n.Addr.Port != 0 && n.Addr.IP.To4() != nil && !slices.Contains(r.nodes, addr) {
			r.nodes = append(r.nodes, addr)
		}
	}
}
