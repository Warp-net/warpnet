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
	"strconv"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/network"
	log "github.com/sirupsen/logrus"
)

type NodeConnector interface {
	Node() warpnet.P2PNode
}

type puncherHost interface {
	ID() warpnet.WarpPeerID
	Network() warpnet.WarpNetwork
	Peerstore() warpnet.WarpPeerstore
}

type Option func(*holePuncher)

type holePuncher struct {
	ctx          context.Context
	host         puncherHost
	punchChan    chan punchRequest
	stopChan     chan struct{}
	closeOnce    sync.Once
	mx           sync.Mutex
	punching     map[warpnet.WarpPeerID]struct{}
	nat          *natState
	predictPorts bool
}

// punchRequest closes dialing once the punch is about to send its first SYN.
type punchRequest struct {
	info    warpnet.WarpAddrInfo
	dialing chan struct{}
}

const (
	punchChanSize = 128
	punchWindow   = 90 * time.Second
	punchInterval = 2 * time.Second
	punchReason   = "holepunch"
	dialingWait   = time.Second

	errPuncherClosed warpnet.WarpError = "holepunch: puncher closed"
)

func NewHolePuncher(ctx context.Context, opts ...Option) *holePuncher {
	h := &holePuncher{
		ctx:       ctx,
		punchChan: make(chan punchRequest, punchChanSize),
		stopChan:  make(chan struct{}),
		punching:  map[warpnet.WarpPeerID]struct{}{},
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// ProbeNAT learns the NAT through the reflector; the host advertises the
// external address of the listen port.
func ProbeNAT(listenPort string, reflector Reflector) Option {
	return func(h *holePuncher) {
		port, err := strconv.Atoi(listenPort)
		if err != nil {
			log.Warnf("holepunch: NAT: listen port %q: %v", listenPort, err)
		}
		h.nat = newNATState(h.ctx, port, reflector)
	}
}

// PredictPorts lets a node behind a predictable symmetric NAT predict the port
// of its next mapping before it punches; needs ProbeNAT. The host advertises the
// prognosis while the punch runs.
func PredictPorts() Option {
	return func(h *holePuncher) {
		h.predictPorts = true
	}
}

func (h *holePuncher) Run(n NodeConnector) {
	h.host = n.Node()
	if h.nat != nil {
		if err := h.nat.run(h.ctx, n.Node()); err != nil {
			log.Warnf("holepunch: NAT: %v", err)
		}
	}
	log.Infoln("holepunch: puncher started")

	go func() {
		for {
			select {
			case <-h.ctx.Done():
				return
			case <-h.stopChan:
				return
			case req := <-h.punchChan:
				go h.punch(req)
			}
		}
	}()
}

func (h *holePuncher) HolePunchHandler(pi warpnet.WarpAddrInfo) {
	if h == nil || h.isStopped() {
		return
	}
	// the prognosis is made before the punch, so the punch takes the predicted port
	predicted := h.predictPorts && h.nat != nil && !h.isPunching(pi.ID) && h.nat.predict(h.ctx)
	req := punchRequest{info: pi, dialing: make(chan struct{})}
	select {
	case h.punchChan <- req:
	default:
		log.Warnf("holepunch: channel overflow %d, dropping peer %s", cap(h.punchChan), pi.ID)
		return
	}
	if !predicted {
		return
	}
	// what the caller sends next, such as a knock, must not take ports before our SYN
	select {
	case <-req.dialing:
	case <-time.After(dialingWait):
	case <-h.ctx.Done():
	}
}

// AddrsFactory adds what the puncher learned of the NAT to the addresses of the
// host: the external address of the listen port, or the prognosis of the punch
// running now.
func (h *holePuncher) AddrsFactory(addrs []warpnet.WarpAddress) []warpnet.WarpAddress {
	if h == nil || h.nat == nil {
		return addrs
	}
	return append(addrs, h.nat.addrs()...)
}

func (h *holePuncher) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if h.nat != nil {
			h.nat.close()
		}
		close(h.stopChan)
		log.Infoln("holepunch: puncher closed")
	})
}

func (h *holePuncher) isPunching(id warpnet.WarpPeerID) bool {
	h.mx.Lock()
	defer h.mx.Unlock()
	_, ok := h.punching[id]
	return ok
}

func (h *holePuncher) isStopped() bool {
	select {
	case <-h.stopChan:
		return true
	default:
		return false
	}
}

func (h *holePuncher) punch(req punchRequest) {
	dialing := sync.OnceFunc(func() { close(req.dialing) })
	defer dialing()
	info := req.info
	var addrs []warpnet.WarpAddress
	for _, a := range info.Addrs {
		if !warpnet.IsRelayMultiaddress(a) {
			addrs = append(addrs, a)
		}
	}
	if info.ID == h.host.ID() || len(addrs) == 0 || warpnet.IsDirectlyConnected(h.host.Network(), info.ID) {
		return
	}
	// a punch already running dials these too: a knock back carries the
	// prognosis of the peer's next mapping
	h.host.Peerstore().AddAddrs(info.ID, addrs, punchWindow)
	h.mx.Lock()
	_, isPunching := h.punching[info.ID]
	h.punching[info.ID] = struct{}{}
	h.mx.Unlock()
	if isPunching {
		return
	}
	defer func() {
		h.mx.Lock()
		delete(h.punching, info.ID)
		h.mx.Unlock()
	}()

	dialing()
	if err := h.dial(info.ID); err != nil {
		log.Debugf("holepunch: punch to peer %s failed: %v", info.ID, err)
		return
	}
	log.Infof("holepunch: punched a direct connection to peer %s", info.ID)
}

func (h *holePuncher) dial(id warpnet.WarpPeerID) error {
	ctx, cancel := context.WithTimeout(h.ctx, punchWindow)
	defer cancel()
	var lastErr error
	for attempt := 0; ; attempt++ {
		if warpnet.IsDirectlyConnected(h.host.Network(), id) {
			return nil
		}
		attemptStart := time.Now()
		dialCtx := network.WithDialPeerTimeout(network.WithForceDirectDial(ctx, punchReason), punchInterval)
		_, lastErr = h.host.Network().DialPeer(dialCtx, id)
		select {
		case <-h.stopChan:
			return errPuncherClosed
		case <-ctx.Done():
			return fmt.Errorf("holepunch: %d attempts: %w", attempt+1, errors.Join(ctx.Err(), lastErr))
		case <-time.After(punchInterval - time.Since(attemptStart)):
		}
	}
}
