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
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/libp2p/go-libp2p/core/network"
	log "github.com/sirupsen/logrus"
)

type Rendezvous interface {
	FindPeers(ctx context.Context) []warpnet.WarpAddrInfo
	FindPeer(ctx context.Context, id warpnet.WarpPeerID) (warpnet.WarpAddrInfo, error)
	Knock(ctx context.Context, id warpnet.WarpPeerID) error
	Knocks(ctx context.Context) []warpnet.WarpAddrInfo
}

type puncherHost interface {
	ID() warpnet.WarpPeerID
	Network() warpnet.WarpNetwork
	Peerstore() warpnet.WarpPeerstore
}

type holePuncher struct {
	ctx        context.Context
	cancel     context.CancelFunc
	rendezvous Rendezvous
	host       puncherHost
	notifiee   *warpnet.WarpNotifyBundle
	mx         sync.Mutex
	punching   map[warpnet.WarpPeerID]struct{}
	isRunning  atomic.Bool
}

const (
	boardInterval      = 30 * time.Minute
	boardRetryInterval = 5 * time.Minute
	enoughDirectPeers  = 10
	knocksInterval     = 20 * time.Second
	directDialTimeout  = 5 * time.Second
	initiatorWindow    = 90 * time.Second
	responderWindow    = 60 * time.Second
	punchInterval      = 2 * time.Second
	punchReason        = "holepunch"
)

func NewHolePuncher(ctx context.Context, rendezvous Rendezvous) *holePuncher {
	ctx, cancel := context.WithCancel(ctx)
	return &holePuncher{
		ctx:        ctx,
		cancel:     cancel,
		rendezvous: rendezvous,
		punching:   map[warpnet.WarpPeerID]struct{}{},
	}
}

func (h *holePuncher) Start(host puncherHost) {
	if h == nil || h.isRunning.Swap(true) {
		return
	}
	h.host = host
	h.notifiee = &warpnet.WarpNotifyBundle{ConnectedF: func(_ warpnet.WarpNetwork, c warpnet.WarpConn) {
		if isRelayed(c) && !isDirectlyConnected(h.host, c.RemotePeer()) {
			go h.upgradeRelayed(c.RemotePeer())
		}
	}}
	h.host.Network().Notify(h.notifiee)
	go h.readBoard()
	go h.answerKnocks()
	log.Infoln("holepunch: rendezvous puncher started")
}

func (h *holePuncher) Close() {
	if h == nil || !h.isRunning.Swap(false) {
		return
	}
	h.cancel()
	h.host.Network().StopNotify(h.notifiee)
}

func (h *holePuncher) readBoard() {
	for {
		for _, p := range h.rendezvous.FindPeers(h.ctx) {
			go h.punch(p, true)
		}
		direct := 0
		for _, id := range h.host.Network().Peers() {
			if isDirectlyConnected(h.host, id) {
				direct++
			}
		}
		next := boardInterval
		if direct < enoughDirectPeers {
			next = boardRetryInterval
		}
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (h *holePuncher) answerKnocks() {
	ticker := time.NewTicker(knocksInterval)
	defer ticker.Stop()
	for {
		for _, p := range h.rendezvous.Knocks(h.ctx) {
			go h.punch(p, false)
		}
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *holePuncher) upgradeRelayed(id warpnet.WarpPeerID) {
	info, err := h.rendezvous.FindPeer(h.ctx, id)
	if err != nil {
		log.Debugf("holepunch: find peer %s: %v", id, err)
		return
	}
	h.punch(info, true)
}

func (h *holePuncher) punch(info warpnet.WarpAddrInfo, isInitiator bool) {
	var addrs []warpnet.WarpAddress
	for _, a := range info.Addrs {
		if !warpnet.IsRelayMultiaddress(a) {
			addrs = append(addrs, a)
		}
	}
	if info.ID == h.host.ID() || len(addrs) == 0 || isDirectlyConnected(h.host, info.ID) {
		return
	}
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

	h.host.Peerstore().AddAddrs(info.ID, addrs, initiatorWindow)
	window := responderWindow
	if isInitiator {
		if h.dial(info.ID, directDialTimeout) == nil {
			return
		}
		if err := h.rendezvous.Knock(h.ctx, info.ID); err != nil {
			log.Debugf("holepunch: knock %s: %v", info.ID, err)
			return
		}
		window = initiatorWindow
	}
	if err := h.dial(info.ID, window); err != nil {
		log.Infof("holepunch: %s: %v", info.ID, err)
		return
	}
	log.Infof("holepunch: direct connection to %s", info.ID)
}

func (h *holePuncher) dial(id warpnet.WarpPeerID, window time.Duration) error {
	ctx, cancel := context.WithTimeout(h.ctx, window)
	defer cancel()
	isClient := h.host.ID() < id
	var lastErr error
	for attempt := 0; ; attempt++ {
		if isDirectlyConnected(h.host, id) {
			return nil
		}
		attemptStart := time.Now()
		dialCtx := network.WithForceDirectDial(ctx, punchReason)
		if attempt%2 == 1 {
			dialCtx = network.WithSimultaneousConnect(dialCtx, isClient, punchReason)
		}
		dialCtx = network.WithDialPeerTimeout(dialCtx, punchInterval)
		_, lastErr = h.host.Network().DialPeer(dialCtx, id)
		select {
		case <-ctx.Done():
			return fmt.Errorf("holepunch: %d attempts: %w", attempt+1, errors.Join(ctx.Err(), lastErr))
		case <-time.After(punchInterval - time.Since(attemptStart)):
		}
	}
}

func isDirectlyConnected(host puncherHost, id warpnet.WarpPeerID) bool {
	for _, c := range host.Network().ConnsToPeer(id) {
		if !isRelayed(c) {
			return true
		}
	}
	return false
}
