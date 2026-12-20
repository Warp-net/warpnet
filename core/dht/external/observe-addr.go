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

package external

import (
	"crypto/rand"
	"net"
	"net/netip"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	maxReplySize   = 1500
	transactionLen = 2

	errNoReplyAddr = mainlineError("the reply carries no address")
)

// BootstrapNodes are the global bootstrap nodes of Mainline.
func BootstrapNodes() []string {
	return append([]string(nil), btdht.DefaultGlobalBootstrapHostPorts...)
}

// ObserveAddr sends a Mainline find_node to target from conn and returns the
// address the node saw the query come from (BEP 42) and the IPv4 nodes its
// reply names. The deadline of conn bounds the wait.
func ObserveAddr(conn *net.UDPConn, target *net.UDPAddr) (observed netip.AddrPort, nodes []string, err error) {
	var id, find krpc.ID
	_, _ = rand.Read(id[:])
	_, _ = rand.Read(find[:])
	txn := make([]byte, transactionLen)
	_, _ = rand.Read(txn)
	query, err := bencode.Marshal(krpc.Msg{
		T: string(txn), Y: krpc.YQuery, Q: "find_node", A: &krpc.MsgArgs{ID: id, Target: find},
	})
	if err != nil {
		return observed, nil, err
	}
	if _, err := conn.WriteToUDP(query, target); err != nil {
		return observed, nil, err
	}

	buf := make([]byte, maxReplySize)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return observed, nil, err
		}
		if !from.IP.Equal(target.IP) || from.Port != target.Port {
			continue
		}
		var reply krpc.Msg
		if bencode.Unmarshal(buf[:n], &reply) != nil || reply.T != string(txn) {
			continue
		}
		if reply.R != nil {
			for _, node := range reply.R.Nodes {
				if node.Addr.Port != 0 && node.Addr.IP.To4() != nil {
					nodes = append(nodes, node.Addr.String())
				}
			}
		}
		ip, ok := netip.AddrFromSlice(reply.IP.IP)
		if !ok || reply.IP.Port == 0 {
			return observed, nodes, errNoReplyAddr
		}
		return netip.AddrPortFrom(ip.Unmap(), uint16(reply.IP.Port)), nodes, nil //#nosec G115 -- a UDP port
	}
}
