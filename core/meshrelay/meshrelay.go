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

package meshrelay

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/meshrelay"
	"github.com/Warp-net/meshrelay/core"
	"github.com/Warp-net/meshrelay/radio"
	"github.com/Warp-net/warpnet/core/backoff"
	"github.com/Warp-net/warpnet/core/discovery"
	"github.com/Warp-net/warpnet/core/warpnet"
	log "github.com/sirupsen/logrus"
)

type NodeConnector interface {
	Connect(warpnet.WarpAddrInfo) error
	Node() warpnet.P2PNode
}

type puncher interface {
	Start() error
	Close() error
	Punch(ctx context.Context, p warpnet.WarpPeerID) error
}

type MeshRelay struct {
	ctx       context.Context
	cancel    context.CancelFunc
	device    string
	channel   uint32
	service   *meshRelayDiscoveryService
	isRunning *atomic.Bool

	mx    *sync.Mutex
	relay puncher
	radio io.Closer
}

type meshRelayDiscoveryService struct {
	ctx              context.Context
	discoveryHandler discovery.DiscoveryHandler
	node             NodeConnector
	relay            puncher
	mx               *sync.Mutex
}

func (m *meshRelayDiscoveryService) HandlePeerFound(p warpnet.WarpAddrInfo) {
	if m == nil {
		return
	}
	m.mx.Lock()
	n, relay, ctx := m.node, m.relay, m.ctx
	m.mx.Unlock()
	if n == nil || relay == nil || n.Node() == nil {
		log.Warnf("meshrelay: discovery: peer %s heard on the radio, but the node is not ready", p.ID)
		return
	}
	host := n.Node()
	log.Infof("meshrelay: discovery: peer %s heard on the radio, connectedness: %s",
		p.ID, host.Network().Connectedness(p.ID))

	if hasDirectConn(host, p.ID) {
		log.Infof("meshrelay: discovery: peer %s is already connected directly, no punch needed", p.ID)
		m.handover(p)
		return
	}

	known := host.Peerstore().Addrs(p.ID)
	log.Infof("meshrelay: discovery: connecting to peer %s at %d known addresses: %v", p.ID, len(known), known)
	err := n.Connect(p)
	switch {
	case errors.Is(err, backoff.ErrBackoffEnabled):
		log.Infof("meshrelay: discovery: peer %s is backoffed, skipping", p.ID)
		return
	case err == nil && hasDirectConn(host, p.ID):
		log.Infof("meshrelay: discovery: connected to peer %s directly, no punch needed", p.ID)
		m.handover(p)
		return
	case err == nil:
		log.Infof("meshrelay: discovery: peer %s is reachable only through a relay, punching over the radio", p.ID)
	default:
		log.Infof("meshrelay: discovery: connecting to peer %s failed, punching over the radio: %v", p.ID, err)
	}

	start := time.Now()
	if err := relay.Punch(ctx, p.ID); err != nil {
		log.Warnf("meshrelay: discovery: punch to peer %s failed after %s: %v",
			p.ID, time.Since(start).Round(time.Millisecond), err)
		return
	}
	log.Infof("meshrelay: discovery: punch to peer %s succeeded in %s, direct connection: %t",
		p.ID, time.Since(start).Round(time.Millisecond), hasDirectConn(host, p.ID))
	m.handover(p)
}

func (m *meshRelayDiscoveryService) handover(p warpnet.WarpAddrInfo) {
	if m.discoveryHandler == nil {
		return
	}
	log.Debugf("meshrelay: discovery: handing peer %s over to discovery", p.ID)
	m.discoveryHandler(p)
}

func NewMeshRelay(
	ctx context.Context, discoveryHandler discovery.DiscoveryHandler, device string, channel uint32,
) *MeshRelay {
	service := &meshRelayDiscoveryService{
		ctx:              ctx,
		discoveryHandler: discoveryHandler,
		mx:               new(sync.Mutex),
	}
	return &MeshRelay{
		ctx:       ctx,
		device:    device,
		channel:   channel,
		service:   service,
		isRunning: new(atomic.Bool),
		mx:        new(sync.Mutex),
	}
}

func (m *MeshRelay) Start(n NodeConnector) {
	if m == nil {
		return
	}
	if m.device == "" {
		log.Infoln("meshrelay: disabled, no Meshtastic board configured")
		return
	}
	if !m.isRunning.CompareAndSwap(false, true) {
		return
	}

	ctx, cancel := context.WithCancel(m.ctx)
	m.mx.Lock()
	m.cancel = cancel
	m.mx.Unlock()

	m.service.mx.Lock()
	m.service.node = n
	m.service.ctx = ctx
	m.service.mx.Unlock()

	go func() {
		log.Infof("meshrelay: opening Meshtastic board %s", m.device)
		start := time.Now()
		dev, err := radio.Dial(ctx, m.device, radio.WithLogger(log.StandardLogger()))
		if err != nil {
			log.Errorf("meshrelay: failed to open Meshtastic board %s: %v", m.device, err)
			cancel()
			m.isRunning.Store(false)
			return
		}
		log.Infof("meshrelay: board %s opened in %s: node !%08x, channel utilization %.1f%%",
			m.device, time.Since(start).Round(time.Millisecond), dev.OwnNodeNum(), dev.ChannelUtilization())

		relay := meshrelay.NewMeshRelayService(
			n.Node(), dev, warpnet.WarpnetName, m.service,
			meshrelay.WithChannel(m.channel),
			meshrelay.WithLogger(log.StandardLogger()),
			meshrelay.WithTracer(tracer{}),
		)

		m.mx.Lock()
		defer m.mx.Unlock()
		if ctx.Err() != nil {
			_ = dev.Close()
			log.Infoln("meshrelay: closed while the board was opening")
			return
		}

		m.service.mx.Lock()
		m.service.relay = relay
		m.service.mx.Unlock()

		if err := relay.Start(); err != nil {
			_ = dev.Close()
			cancel()
			m.isRunning.Store(false)
			log.Errorf("meshrelay: failed to start on board %s: %v", m.device, err)
			return
		}
		m.relay, m.radio = relay, dev
		log.Infof("meshrelay: service started on board %s, channel %d", m.device, m.channel)
	}()
}

func (m *MeshRelay) Close() {
	if m == nil || !m.isRunning.Load() {
		return
	}
	m.mx.Lock()
	if m.cancel != nil {
		m.cancel()
	}
	relay, dev := m.relay, m.radio
	m.relay, m.radio = nil, nil
	m.mx.Unlock()

	if relay != nil {
		if err := relay.Close(); err != nil {
			log.Errorf("meshrelay: failed to close: %v", err)
		}
	}
	if dev != nil {
		if err := dev.Close(); err != nil {
			log.Errorf("meshrelay: failed to close board %s: %v", m.device, err)
		}
	}
	m.isRunning.Store(false)
	log.Infoln("meshrelay: service closed")
}

func hasDirectConn(host warpnet.P2PNode, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !c.Stat().Limited {
			return true
		}
	}
	return false
}

type tracer struct{}

func (tracer) Trace(e *meshrelay.Event) {
	remote := "-"
	if e.Remote != "" {
		remote = e.Remote.String()
	}
	switch evt := e.Evt.(type) {
	case meshrelay.HelloSentEvt:
		if evt.To == core.BroadcastAddr {
			log.Infoln("meshrelay: radio: HELLO broadcast")
			return
		}
		log.Infof("meshrelay: radio: HELLO sent to node !%08x", evt.To)
	case meshrelay.PeerFoundEvt:
		log.Infof("meshrelay: radio: peer %s found: node !%08x, hops %d", remote, evt.NodeNum, evt.Hops)
	case meshrelay.WhoHasSentEvt:
		log.Infof("meshrelay: radio: WHO_HAS sent for peer %s", remote)
	case meshrelay.PunchRequestSentEvt:
		log.Infof("meshrelay: radio: PUNCH_REQ sent to peer %s: session %x, attempt %d, start at %s",
			remote, evt.Session, evt.Attempt, evt.At.Format(time.RFC3339Nano))
	case meshrelay.PunchRequestReceivedEvt:
		log.Infof("meshrelay: radio: PUNCH_REQ received from peer %s: session %x, start at %s",
			remote, evt.Session, evt.At.Format(time.RFC3339Nano))
	case meshrelay.PunchAckEvt:
		log.Infof("meshrelay: radio: PUNCH_ACK from peer %s: session %x, radio RTT %s, start at %s",
			remote, evt.Session, evt.RTT.Round(time.Millisecond), evt.At.Format(time.RFC3339Nano))
	case meshrelay.PunchNackEvt:
		if evt.Sent {
			log.Warnf("meshrelay: radio: PUNCH_NACK sent to peer %s: session %x, reason %s", remote, evt.Session, evt.Reason)
			return
		}
		log.Warnf("meshrelay: radio: PUNCH_NACK from peer %s: session %x, reason %s", remote, evt.Session, evt.Reason)
	case meshrelay.PunchStartEvt:
		log.Infof("meshrelay: punch: dialing peer %s as %s: session %x, late by %s, addresses %v",
			remote, evt.Role, evt.Session, evt.Late.Round(time.Millisecond), evt.Addrs)
	case meshrelay.PunchEndEvt:
		if evt.Success {
			log.Infof("meshrelay: punch: peer %s connected as %s: session %x, took %s",
				remote, evt.Role, evt.Session, evt.Elapsed.Round(time.Millisecond))
			return
		}
		log.Warnf("meshrelay: punch: peer %s failed as %s: session %x, took %s: %s",
			remote, evt.Role, evt.Session, evt.Elapsed.Round(time.Millisecond), evt.Error)
	case meshrelay.BadMessageEvt:
		log.Warnf("meshrelay: radio: bad message from node !%08x (peer %s): %s", evt.From, remote, evt.Reason)
	default:
		log.Infof("meshrelay: radio: peer %s: %T %+v", remote, evt, evt)
	}
}
