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
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/warpnet/core/warpnet"
	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	probeTimeout   = 2 * time.Second
	maxReplySize   = 1500
	maxProbeNodes  = 64
	transactionLen = 2

	errNoProbeNodes warpnet.WarpError = "holepunch: no Mainline nodes to probe"
	errNoReplyAddr  warpnet.WarpError = "holepunch: the reply carries no external address"
)

// mainlineProber asks Mainline nodes for nodes, each time from a fresh UDP
// socket, and reads the external address the node saw (BEP 42): every probe is
// a new mapping of the NAT.
type mainlineProber struct {
	mx    sync.Mutex
	nodes []string
}

// newMainlineProber starts from the bootstrap nodes, the global Mainline ones
// if none, as the DHT does.
func newMainlineProber(bootstrap []string) *mainlineProber {
	if len(bootstrap) == 0 {
		bootstrap = btdht.DefaultGlobalBootstrapHostPorts
	}
	return &mainlineProber{nodes: append([]string(nil), bootstrap...)}
}

func (p *mainlineProber) ProbeTargets(_ context.Context, n int) ([]string, error) {
	p.mx.Lock()
	targets := append([]string(nil), p.nodes...)
	p.mx.Unlock()
	if len(targets) == 0 {
		return nil, errNoProbeNodes
	}
	mrand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] }) //nolint:gosec // probe order, not crypto
	return targets[:min(n, len(targets))], nil
}

func (p *mainlineProber) Probe(ctx context.Context, dst string) (natpredict.Observation, error) {
	raddr, err := net.ResolveUDPAddr("udp4", dst)
	if err != nil {
		return natpredict.Observation{}, err
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return natpredict.Observation{}, err
	}
	defer func() { _ = conn.Close() }()

	deadline := time.Now().Add(probeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	var id, target krpc.ID
	_, _ = rand.Read(id[:])
	_, _ = rand.Read(target[:])
	txn := make([]byte, transactionLen)
	_, _ = rand.Read(txn)
	query, err := bencode.Marshal(krpc.Msg{
		T: string(txn), Y: krpc.YQuery, Q: "find_node", A: &krpc.MsgArgs{ID: id, Target: target},
	})
	if err != nil {
		return natpredict.Observation{}, err
	}
	sent := time.Now()
	if _, err := conn.WriteToUDP(query, raddr); err != nil {
		return natpredict.Observation{}, err
	}

	buf := make([]byte, maxReplySize)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return natpredict.Observation{}, err
		}
		if !from.IP.Equal(raddr.IP) || from.Port != raddr.Port {
			continue
		}
		var reply krpc.Msg
		if bencode.Unmarshal(buf[:n], &reply) != nil || reply.T != string(txn) {
			continue
		}
		if reply.R != nil {
			p.addTargets(reply.R.Nodes)
		}
		ext, ok := netip.AddrFromSlice(reply.IP.IP)
		if !ok || reply.IP.Port == 0 {
			return natpredict.Observation{}, errNoReplyAddr
		}
		return natpredict.Observation{
			Time:      sent,
			LocalPort: conn.LocalAddr().(*net.UDPAddr).Port,
			Dest:      dst,
			ExtIP:     ext.Unmap(),
			ExtPort:   reply.IP.Port,
		}, nil
	}
}

func (p *mainlineProber) addTargets(nodes krpc.CompactIPv4NodeInfo) {
	p.mx.Lock()
	defer p.mx.Unlock()
	for _, n := range nodes {
		if len(p.nodes) >= maxProbeNodes {
			return
		}
		addr := n.Addr.String()
		if n.Addr.Port != 0 && n.Addr.IP.To4() != nil && !slices.Contains(p.nodes, addr) {
			p.nodes = append(p.nodes, addr)
		}
	}
}
