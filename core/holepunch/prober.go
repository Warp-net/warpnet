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
	"net/netip"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/warpnet/core/warpnet"
)

const errNoTargets warpnet.WarpError = "holepunch: the address observer knows no targets"

// AddrObserver tells which address a remote node sees a request come from. Every
// ObserveAddr sends from one socket, so a call to a new node is a new mapping
// only on a NAT that maps by destination.
type AddrObserver interface {
	ObserveTargets(n int) []string
	ObserveAddr(ctx context.Context, target string) (local, observed netip.AddrPort, err error)
}

// prober samples the NAT through a AddrObserver for the prognosis model.
type prober struct {
	observer AddrObserver
}

func (p prober) ProbeTargets(_ context.Context, n int) ([]string, error) {
	targets := p.observer.ObserveTargets(n)
	if len(targets) == 0 {
		return nil, errNoTargets
	}
	return targets, nil
}

func (p prober) Probe(ctx context.Context, target string) (natpredict.Observation, error) {
	sent := time.Now()
	local, observed, err := p.observer.ObserveAddr(ctx, target)
	if err != nil {
		return natpredict.Observation{}, err
	}
	return natpredict.Observation{
		Time:      sent,
		LocalPort: int(local.Port()),
		Dest:      target,
		ExtIP:     observed.Addr(),
		ExtPort:   int(observed.Port()),
	}, nil
}
