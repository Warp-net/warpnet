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
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/network"
	manet "github.com/multiformats/go-multiaddr/net"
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
	punchChan    chan *punchRequest
	stopChan     chan struct{}
	closeOnce    sync.Once
	mx           sync.Mutex
	punching     map[warpnet.WarpPeerID]struct{}
	dcutrRounds  map[warpnet.WarpPeerID]dcutrRound
	nat          atomic.Pointer[natState]
	observer     *addrObserver
	listenPort   int
	probeNAT     bool
	predictPorts bool
	// predicting holds the next prognosis back until the punch before it has
	// taken its port: a second one for the same peer would replace a right one
	predicting sync.Mutex
}

// punchRequest is a peer to punch and the signal the punch gives once its
// first SYN goes out.
// dcutrRound is the prognosis of the mapping the first try of DCUtR made. The
// NAT keeps that mapping for the next tries, so each sends the next ports of it.
type dcutrRound struct {
	untried []warpnet.WarpAddress
	at      time.Time
}

type punchRequest struct {
	info          warpnet.WarpAddrInfo
	dialingSignal chan struct{}
	once          sync.Once
}

func newPunchRequest(info warpnet.WarpAddrInfo) *punchRequest {
	return &punchRequest{info: info, dialingSignal: make(chan struct{})}
}

// startDialing tells the handler waiting on the request that the first SYN
// goes out now.
func (r *punchRequest) startDialing() {
	r.once.Do(func() { close(r.dialingSignal) })
}

const (
	punchChanSize = 128
	punchWindow   = 90 * time.Second
	punchInterval = 2 * time.Second
	punchReason   = "holepunch"
	dialingWait   = time.Second
	// libp2p on a phone dials at most 16 addresses of one IP in a row
	dcutrPorts = 5
	dcutrTries = 3
	// dcutrTryGap is longer than the 10 s dial between two tries
	dcutrTryGap = 15 * time.Second

	errPuncherClosed warpnet.WarpError = "holepunch: puncher closed"
)

func NewHolePuncher(ctx context.Context, opts ...Option) *holePuncher {
	h := &holePuncher{
		ctx:         ctx,
		punchChan:   make(chan *punchRequest, punchChanSize),
		stopChan:    make(chan struct{}),
		punching:    map[warpnet.WarpPeerID]struct{}{},
		dcutrRounds: map[warpnet.WarpPeerID]dcutrRound{},
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// ProbeNAT learns the NAT by asking nodes over observe, the bootstrap ones and
// those they name, which address they see. The host advertises the external
// address of the listen port.
func ProbeNAT(listenPort string, observe ObserveFunc, bootstrap ...string) Option {
	return func(h *holePuncher) {
		port, err := strconv.Atoi(listenPort)
		if err != nil {
			log.Warnf("holepunch: NAT: listen port %q: %v", listenPort, err)
		}
		h.listenPort, h.probeNAT = port, true
		h.observer = newAddrObserver(observe, bootstrap...)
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
	if h.probeNAT {
		nat := newNATState(h.ctx, h.listenPort, h.observer)
		h.nat.Store(nat)
		if err := nat.run(h.ctx, n.Node()); err != nil {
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
	nat := h.nat.Load()
	h.predicting.Lock()
	defer h.predicting.Unlock()
	predicted := h.predictPorts && nat != nil && !h.isPunching(pi.ID) && nat.predict(h.ctx)
	req := newPunchRequest(pi)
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
	case <-req.dialingSignal:
	case <-time.After(dialingWait):
	case <-h.ctx.Done():
	}
}

// AddrsFactory adds what the puncher learned of the NAT to the addresses of the
// host: the external address of the listen port, or the prognosis of the punch
// running now.
func (h *holePuncher) AddrsFactory(addrs []warpnet.WarpAddress) []warpnet.WarpAddress {
	if h == nil {
		return addrs
	}
	nat := h.nat.Load()
	if nat == nil {
		return addrs
	}
	return append(addrs, nat.addrs()...)
}

// FilterLocal makes DCUtR send the predicted ports of the mapping it is about to
// make. The other addresses at the same IP are left out: a symmetric NAT made
// them for others. If a punch without DCUtR made the mapping, the host advertises
// its ports already.
func (h *holePuncher) FilterLocal(id warpnet.WarpPeerID, addrs []warpnet.WarpAddress) []warpnet.WarpAddress {
	nat := h.nat.Load()
	if !h.predictPorts || nat == nil {
		return addrs
	}
	// a punch before the NAT is known makes a mapping nobody predicted, and the
	// NAT keeps it for the punches that follow
	select {
	case <-nat.firstProbe:
	case <-time.After(probeSeries):
	case <-h.ctx.Done():
	}
	if !nat.isPredictable() {
		return addrs
	}
	h.mx.Lock()
	maps.DeleteFunc(h.dcutrRounds, func(_ warpnet.WarpPeerID, r dcutrRound) bool {
		return len(r.untried) == 0 || time.Since(r.at) > dcutrTryGap
	})
	untried := h.dcutrRounds[id].untried
	h.mx.Unlock()
	if len(untried) == 0 {
		h.predicting.Lock()
		if !h.isPunching(id) {
			untried = nat.nextAddrs(h.ctx)
		}
		h.predicting.Unlock()
	}
	if len(untried) == 0 {
		return addrs
	}
	count := min(dcutrPorts, len(untried))
	h.mx.Lock()
	h.dcutrRounds[id] = dcutrRound{untried: untried[count:], at: time.Now()}
	h.mx.Unlock()

	ip, _ := manet.ToIP(untried[0])
	filtered := slices.Clone(untried[:count])
	for _, a := range addrs {
		if other, err := manet.ToIP(a); err != nil || !other.Equal(ip) {
			filtered = append(filtered, a)
		}
	}
	return filtered
}

func (h *holePuncher) FilterRemote(_ warpnet.WarpPeerID, addrs []warpnet.WarpAddress) []warpnet.WarpAddress {
	return addrs
}

func (h *holePuncher) Close() {
	if h == nil {
		return
	}
	h.closeOnce.Do(func() {
		if nat := h.nat.Load(); nat != nil {
			nat.close()
		}
		if h.observer != nil {
			h.observer.Close()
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

func (h *holePuncher) punch(req *punchRequest) {
	defer req.startDialing()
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

	req.startDialing()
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
