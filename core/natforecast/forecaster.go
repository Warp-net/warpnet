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

// Package natforecast plugs github.com/Warp-net/libp2p-nat-predict into the
// node. It is the only package that imports the library: the DHT takes its
// Predict method as a plain function, so removing this package and its wiring
// removes the library.
package natforecast

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/dcutr"
	log "github.com/sirupsen/logrus"
)

const forecastPorts = 8

type Forecaster struct {
	svc        dcutr.Service
	prober     *krpcProber
	listenPort int
}

func New(ctx context.Context, listenPort int) *Forecaster {
	prober := &krpcProber{}
	logger := slog.New(slog.NewTextHandler(log.StandardLogger().WriterLevel(log.DebugLevel), nil))
	return &Forecaster{
		svc:        dcutr.New(ctx, dcutr.Config{ListenPort: listenPort, Logger: logger}, prober),
		prober:     prober,
		listenPort: listenPort,
	}
}

// Run feeds the TCP mappings identify reports to the model.
func (f *Forecaster) Run(h dcutr.Host) error {
	if f == nil {
		return nil
	}
	return f.svc.Run(h)
}

func (f *Forecaster) Close() {
	if f == nil {
		return
	}
	f.svc.Close()
}

// Predict probes the given Mainline nodes and returns the TCP addresses the NAT
// will most likely map the next outbound connection from the listen port to,
// best first. It returns nothing for a NAT whose allocator is not predictable.
func (f *Forecaster) Predict(ctx context.Context, nodes []string) []string {
	if f == nil {
		return nil
	}
	f.prober.setTargets(nodes)
	start := time.Now()
	sent, answered, err := f.svc.ProbeNow(ctx)
	if err != nil {
		log.Debugf("natforecast: probes: %v", err)
	}
	fc := f.forecast(time.Now())
	ports := make([]int, 0, len(fc.Candidates))
	for _, c := range fc.Candidates {
		ports = append(ports, c.Port)
	}
	log.Infof(
		"natforecast: class %s (%.2f), coverage %.2f, %d mappings, probes %d/%d in %s, ports %v",
		fc.Class, fc.Confidence, fc.Coverage, fc.Observations, answered, sent,
		time.Since(start).Round(time.Millisecond), ports,
	)
	if !fc.Class.Predictable() || !fc.ExtIP.Is4() {
		return nil
	}
	addrs := make([]string, 0, len(ports))
	for _, p := range ports {
		addrs = append(addrs, fmt.Sprintf("/ip4/%s/tcp/%d", fc.ExtIP, p))
	}
	return addrs
}

// forecast prefers the TCP model and falls back to the UDP one when its
// mappings are fresher: the probes are UDP, and a NAT usually runs one
// allocator for both protocols.
func (f *Forecaster) forecast(at time.Time) natpredict.Forecast {
	tcp := f.svc.Forecast(dcutr.TCP, at, f.listenPort, forecastPorts)
	udp := f.svc.Forecast(dcutr.UDP, at, f.listenPort, forecastPorts)
	if tcp.Observations > 0 && !tcp.ObservedAt.Before(udp.ObservedAt) {
		return tcp
	}
	return udp
}
