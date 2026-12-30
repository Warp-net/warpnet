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
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/dcutr"
	"github.com/Warp-net/warpnet/core/warpnet"
	log "github.com/sirupsen/logrus"
)

const (
	prognosisPorts = 8
	maxPrognosis   = dcutrPorts * dcutrTries
	probeSeries    = 5 * time.Second
	// probeReuse serves the punches that waited for a series with its mappings;
	// later ones need new mappings, other hosts take the ports meanwhile
	probeReuse = 100 * time.Millisecond
	natRecheck = 10 * time.Minute
	// natRetry probes again soon while the class is unknown: a busy DHT left
	// too few answers
	natRetry = time.Minute
)

// natState learns the NAT from Mainline probes (github.com/Warp-net/libp2p-nat-predict):
// the external IP, the port allocator and, for a predictable symmetric one, the
// prognosis of the next mapping. The host advertises what it learned.
type natState struct {
	svc        dcutr.Service
	listenPort int
	firstProbe chan struct{} // closed once the series at the start has ended
	// probing makes a punch wait for a series in flight: its SYN would take a
	// port in the middle of the series
	probing sync.Mutex

	mx          sync.Mutex
	class       natpredict.Class
	extIP       netip.Addr
	probed      time.Time
	prognosis   []warpnet.WarpAddress
	prognosisAt time.Time
}

func newNATState(ctx context.Context, listenPort int, observer AddrObserver) *natState {
	cfg := dcutr.Config{ListenPort: listenPort, Logger: slog.New(slog.DiscardHandler), ProbeGap: time.Nanosecond}
	return &natState{
		svc:        dcutr.New(ctx, cfg, prober{observer: observer}),
		listenPort: listenPort,
		firstProbe: make(chan struct{}),
	}
}

// run feeds the TCP mappings identify reports to the model and probes the NAT
// every natRecheck, every natRetry while the class is unknown.
func (n *natState) run(ctx context.Context, h dcutr.Host) error {
	if err := n.svc.Run(h); err != nil {
		return err
	}
	go func() {
		n.probe(ctx)
		close(n.firstProbe)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(n.recheck()):
				n.probe(ctx)
			}
		}
	}()
	return nil
}

// recheck is the time to the next probe: natRetry while the class is unknown.
func (n *natState) recheck() time.Duration {
	n.mx.Lock()
	defer n.mx.Unlock()
	if n.class == "" || n.class == natpredict.ClassUnknown {
		return natRetry
	}
	return natRecheck
}

func (n *natState) close() {
	n.svc.Close()
}

// predict keeps the prognosis of the next mapping for the punch about to start
// and reports whether it made one. A NAT a recent probe found unpredictable is
// not probed again before natRecheck.
func (n *natState) predict(ctx context.Context) bool {
	prognosis := n.nextAddrs(ctx)
	if len(prognosis) == 0 {
		return false
	}
	n.mx.Lock()
	n.prognosis, n.prognosisAt = prognosis[:min(prognosisPorts, len(prognosis))], time.Now()
	n.mx.Unlock()
	return true
}

// nextAddrs are the external addresses the next mapping most likely gets, the
// likeliest first; none if the NAT needs no prognosis or allows none.
func (n *natState) nextAddrs(ctx context.Context) (prognosis []warpnet.WarpAddress) {
	n.mx.Lock()
	known := n.class != "" && n.class != natpredict.ClassUnknown && !n.class.Predictable() && time.Since(n.probed) < natRecheck
	n.mx.Unlock()
	if known {
		return nil
	}
	prog, ok := n.probe(ctx)
	if !ok || !prog.Class.Predictable() || !prog.ExtIP.Is4() {
		return nil
	}
	for _, c := range prog.Candidates {
		if a, err := warpnet.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", prog.ExtIP, c.Port)); err == nil {
			prognosis = append(prognosis, a)
		}
	}
	return prognosis
}

func (n *natState) isPredictable() bool {
	n.mx.Lock()
	defer n.mx.Unlock()
	return n.class.Predictable()
}

func (n *natState) probe(ctx context.Context) (natpredict.Prognosis, bool) {
	n.probing.Lock()
	defer n.probing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, probeSeries)
	defer cancel()
	start := time.Now()
	n.mx.Lock()
	probed := n.probed
	n.mx.Unlock()
	var sent, answered int
	if start.Sub(probed) > probeReuse {
		sent, answered, _ = n.svc.ProbeNow(ctx)
		if answered == 0 {
			return natpredict.Prognosis{}, false
		}
		probed = time.Now()
	}
	prog := n.best(time.Now())
	if prog.Observations == 0 {
		return natpredict.Prognosis{}, false
	}
	n.mx.Lock()
	n.class, n.extIP, n.probed = prog.Class, prog.ExtIP, probed
	n.mx.Unlock()

	likeliest := prog.Candidates[:min(prognosisPorts, len(prog.Candidates))]
	ports := make([]int, 0, len(likeliest))
	for _, c := range likeliest {
		ports = append(ports, c.Port)
	}
	log.Infof(
		"holepunch: NAT: class %s (%.2f), external IP %s, coverage %.2f, %d mappings, probes %d/%d in %s, ports %v",
		prog.Class, prog.Confidence, prog.ExtIP, prog.Coverage, prog.Observations, answered, sent,
		time.Since(start).Round(time.Millisecond), ports,
	)
	return prog, true
}

// best prefers the TCP model and takes the UDP one when its mappings are
// fresher: the probes are UDP, and a NAT usually runs one allocator for both.
func (n *natState) best(at time.Time) natpredict.Prognosis {
	tcp := n.svc.Prognosis(dcutr.TCP, at, n.listenPort, maxPrognosis)
	udp := n.svc.Prognosis(dcutr.UDP, at, n.listenPort, maxPrognosis)
	if tcp.Observations > 0 && !tcp.ObservedAt.Before(udp.ObservedAt) {
		return tcp
	}
	return udp
}

// addrs is the prognosis of the punch running now, or else the external
// address of the listen port once a probe saw the external IP, whatever the
// class. Behind a symmetric NAT the port of the latter is
// wrong, but a peer that dials it opens its own NAT towards our IP, which is
// all a cone NAT needs to let our SYN in; the prognosis does the same and
// keeps every address it carries within the dials libp2p runs at once.
func (n *natState) addrs() []warpnet.WarpAddress {
	n.mx.Lock()
	defer n.mx.Unlock()
	if len(n.prognosis) > 0 && time.Since(n.prognosisAt) <= punchWindow {
		return slices.Clone(n.prognosis)
	}
	if !n.extIP.Is4() {
		return nil
	}
	a, err := warpnet.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", n.extIP, n.listenPort))
	if err != nil {
		return nil
	}
	return []warpnet.WarpAddress{a}
}
