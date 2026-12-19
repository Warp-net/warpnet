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

package natforecast

import (
	"context"
	"crypto/rand"
	"errors"
	mrand "math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	probeTimeout   = 2 * time.Second
	maxReplySize   = 1500
	transactionLen = 2
)

var (
	errNoTargets = errors.New("natforecast: no DHT nodes to probe")
	errNoAddress = errors.New("natforecast: the reply carries no external address")
)

// krpcProber pings Mainline nodes, each time from a fresh UDP socket, and reads
// the external address the node saw (BEP 42). A fresh socket makes every
// probe a new mapping, even towards a node the DHT socket already talks to.
type krpcProber struct {
	mx    sync.Mutex
	nodes []string
}

func (p *krpcProber) setTargets(nodes []string) {
	p.mx.Lock()
	defer p.mx.Unlock()
	p.nodes = append(p.nodes[:0], nodes...)
}

func (p *krpcProber) ProbeTargets(_ context.Context, n int) ([]string, error) {
	p.mx.Lock()
	targets := append([]string(nil), p.nodes...)
	p.mx.Unlock()
	if len(targets) == 0 {
		return nil, errNoTargets
	}
	mrand.Shuffle(len(targets), func(i, j int) { targets[i], targets[j] = targets[j], targets[i] })
	return targets[:min(n, len(targets))], nil
}

func (p *krpcProber) Probe(ctx context.Context, dst string) (natpredict.Observation, error) {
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

	var id krpc.ID
	_, _ = rand.Read(id[:])
	txn := make([]byte, transactionLen)
	_, _ = rand.Read(txn)
	query, err := bencode.Marshal(krpc.Msg{T: string(txn), Y: krpc.YQuery, Q: "ping", A: &krpc.MsgArgs{ID: id}})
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
		ext, ok := netip.AddrFromSlice(reply.IP.IP)
		if !ok || reply.IP.Port == 0 {
			return natpredict.Observation{}, errNoAddress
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
