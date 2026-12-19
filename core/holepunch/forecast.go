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
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/dcutr"
	"github.com/Warp-net/warpnet/core/warpnet"
	log "github.com/sirupsen/logrus"
)

const (
	forecastPorts    = 8
	forecastTimeout  = 5 * time.Second
	forecastProbeGap = 3 * time.Second
	forecastRecheck  = 10 * time.Minute
)

// portForecast forecasts the port a symmetric NAT maps the next connection from
// the listen port to (github.com/Warp-net/libp2p-nat-predict). While a punch
// runs the host advertises the forecast, so the knock carries it to the peer.
type portForecast struct {
	svc        dcutr.Service
	listenPort int
	// probing makes a punch wait for a series in flight: its SYN would take a
	// port in the middle of the series
	probing sync.Mutex

	mx     sync.Mutex
	class  natpredict.Class
	probed time.Time
	addrs  []warpnet.WarpAddress
	at     time.Time
}

func newPortForecast(ctx context.Context, listenPort int, bootstrap []string) *portForecast {
	logger := slog.New(slog.NewTextHandler(log.StandardLogger().WriterLevel(log.DebugLevel), nil))
	cfg := dcutr.Config{ListenPort: listenPort, Logger: logger, ProbeGap: forecastProbeGap}
	return &portForecast{
		svc:        dcutr.New(ctx, cfg, newMainlineProber(bootstrap)),
		listenPort: listenPort,
	}
}

// predict probes the NAT and keeps the forecast of the next mapping. A NAT a
// recent probe found unpredictable is not probed again until forecastRecheck.
func (f *portForecast) predict(ctx context.Context) {
	f.mx.Lock()
	known := f.class != "" && !f.class.Predictable() && time.Since(f.probed) < forecastRecheck
	f.mx.Unlock()
	if known {
		return
	}
	f.probing.Lock()
	defer f.probing.Unlock()
	ctx, cancel := context.WithTimeout(ctx, forecastTimeout)
	defer cancel()
	start := time.Now()
	sent, answered, err := f.svc.ProbeNow(ctx)
	if errors.Is(err, dcutr.ErrRateLimited) || answered == 0 {
		return
	}
	fc := f.best(time.Now())
	ports := make([]int, 0, len(fc.Candidates))
	var addrs []warpnet.WarpAddress
	for _, c := range fc.Candidates {
		ports = append(ports, c.Port)
		if !fc.Class.Predictable() || !fc.ExtIP.Is4() {
			continue
		}
		if a, err := warpnet.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", fc.ExtIP, c.Port)); err == nil {
			addrs = append(addrs, a)
		}
	}
	f.mx.Lock()
	f.class, f.probed, f.addrs, f.at = fc.Class, time.Now(), addrs, time.Now()
	f.mx.Unlock()
	log.Infof(
		"holepunch: forecast: class %s (%.2f), coverage %.2f, %d mappings, probes %d/%d in %s, ports %v",
		fc.Class, fc.Confidence, fc.Coverage, fc.Observations, answered, sent,
		time.Since(start).Round(time.Millisecond), ports,
	)
}

// best prefers the TCP model and takes the UDP one when its mappings are
// fresher: the probes are UDP, and a NAT usually runs one allocator for both.
func (f *portForecast) best(at time.Time) natpredict.Forecast {
	tcp := f.svc.Forecast(dcutr.TCP, at, f.listenPort, forecastPorts)
	udp := f.svc.Forecast(dcutr.UDP, at, f.listenPort, forecastPorts)
	if tcp.Observations > 0 && !tcp.ObservedAt.Before(udp.ObservedAt) {
		return tcp
	}
	return udp
}

// current is the forecast of the punch running now, if any.
func (f *portForecast) current() []warpnet.WarpAddress {
	f.mx.Lock()
	defer f.mx.Unlock()
	if time.Since(f.at) > punchWindow {
		return nil
	}
	return f.addrs
}
