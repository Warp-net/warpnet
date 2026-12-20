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

package holepunch

import (
	"context"
	"crypto/rand"
	"errors"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	observeTimeout   = 2 * time.Second
	maxReplySize     = 1500
	maxAddrObservers = 64
	transactionLen   = 2
	// seriesIdle ends a probe series: the next probe takes a new socket
	seriesIdle = 10 * time.Second

	errNoReplyAddr warpnet.WarpError = "holepunch: the reply carries no address"
)

// addrObserver asks Mainline nodes which address a request comes from (BEP 42).
// The probes of a series go out of one socket, as the RFC 5780 mapping test and
// a STUN symmetric NAT test do: a NAT that maps by endpoint shows one address
// to every node, a symmetric one a new address to every node. A series after
// a pause of seriesIdle takes a new socket, so a node probed again does not
// answer with a mapping the last series left. The nodes a reply names become
// targets too.
type addrObserver struct {
	mx    sync.Mutex
	nodes []string

	sockMx    sync.Mutex // one probe at a time on the socket
	sock      *net.UDPConn
	lastProbe time.Time
}

// newAddrObserver starts from the bootstrap nodes, the global ones if none.
func newAddrObserver(bootstrap ...string) *addrObserver {
	if len(bootstrap) == 0 {
		bootstrap = btdht.DefaultGlobalBootstrapHostPorts
	}
	return &addrObserver{nodes: slices.Clone(bootstrap)}
}

// ObserveTargets is up to n known nodes in random order.
func (r *addrObserver) ObserveTargets(n int) []string {
	r.mx.Lock()
	targets := slices.Clone(r.nodes)
	r.mx.Unlock()
	mrand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] }) //nolint:gosec // target order, not crypto
	return targets[:min(n, len(targets))]
}

// ObserveAddr returns the local address it sent from and the address target saw.
func (r *addrObserver) ObserveAddr(ctx context.Context, target string) (local, observed netip.AddrPort, err error) {
	raddr, err := net.ResolveUDPAddr("udp4", target)
	if err != nil {
		return local, observed, err
	}
	r.sockMx.Lock()
	defer r.sockMx.Unlock()
	conn, err := r.socket()
	if err != nil {
		return local, observed, err
	}
	defer func() {
		if broken(err) {
			r.closeSocket()
		}
	}()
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

// socket is the socket the probes of this series send from, opened on the
// first probe of a series. The caller holds sockMx.
func (r *addrObserver) socket() (*net.UDPConn, error) {
	if r.sock != nil && time.Since(r.lastProbe) > seriesIdle {
		r.closeSocket()
	}
	r.lastProbe = time.Now()
	if r.sock != nil {
		return r.sock, nil
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	r.sock = conn
	return conn, nil
}

// closeSocket drops a broken socket; the next probe opens a new one. The
// caller holds sockMx.
func (r *addrObserver) closeSocket() {
	if r.sock != nil {
		_ = r.sock.Close()
		r.sock = nil
	}
}

// Close closes the socket.
func (r *addrObserver) Close() {
	r.sockMx.Lock()
	defer r.sockMx.Unlock()
	r.closeSocket()
}

// broken reports whether err is a socket failure other than a timeout.
func broken(err error) bool {
	var oe *net.OpError
	return errors.As(err, &oe) && !oe.Timeout()
}

func (r *addrObserver) addTargets(nodes krpc.CompactIPv4NodeInfo) {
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
