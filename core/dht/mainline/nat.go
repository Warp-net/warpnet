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
	"errors"
	"net"
	"sync"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
)

type natType string

const (
	natUnknown   natType = "unknown"
	natPublic    natType = "public"
	natPreserved natType = "preserved"
	natRemapped  natType = "remapped"
	natSymmetric natType = "symmetric"
)

const (
	natProbeNodes   = 8
	natMinVotes     = 2
	natProbeTimeout = 10 * time.Second
)

var errNotEnoughVotes = errors.New("mainline: not enough DHT nodes reported the external address")

type externalAddr struct {
	ip  net.IP
	nat natType
}

func detectExternalAddr(ctx context.Context, s *dht.Server, localPort int) (externalAddr, error) {
	ctx, cancel := context.WithTimeout(ctx, natProbeTimeout)
	defer cancel()

	targets := make([]krpc.NodeAddr, 0, natProbeNodes)
	for _, n := range s.Nodes() {
		if len(targets) == natProbeNodes {
			break
		}
		targets = append(targets, n.Addr)
	}

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		votes = make(map[string][]int)
	)
	for _, t := range targets {
		wg.Go(func() {
			res := s.Query(ctx, dht.NewAddr(t.UDP()), "ping", dht.QueryInput{NumTries: 2})
			if res.ToError() != nil || res.Reply.IP.Port == 0 || res.Reply.IP.IP == nil {
				return
			}
			mx.Lock()
			ip := res.Reply.IP.IP.String()
			votes[ip] = append(votes[ip], res.Reply.IP.Port)
			mx.Unlock()
		})
	}
	wg.Wait()

	var (
		bestIP    string
		bestPorts []int
	)
	for ip, ports := range votes {
		if len(ports) > len(bestPorts) {
			bestIP, bestPorts = ip, ports
		}
	}
	if len(bestPorts) < natMinVotes {
		return externalAddr{nat: natUnknown}, errNotEnoughVotes
	}

	ext := externalAddr{ip: net.ParseIP(bestIP), nat: natPreserved}
	for _, p := range bestPorts {
		if p != bestPorts[0] {
			ext.nat = natSymmetric
			return ext, nil
		}
	}
	if bestPorts[0] != localPort {
		ext.nat = natRemapped
		return ext, nil
	}
	ifaceAddrs, err := net.InterfaceAddrs()
	if err != nil {
		return ext, nil
	}
	for _, a := range ifaceAddrs {
		if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.Equal(ext.ip) {
			ext.nat = natPublic
		}
	}
	return ext, nil
}
