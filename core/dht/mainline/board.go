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
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
)

const (
	boardSlots         = 32
	boardParallelReads = 8
	boardReadInterval  = 30 * time.Minute
	boardRetryInterval = 5 * time.Minute
	boardEnoughPeers   = 10
)

func (m *Mainline) runBoard(ctx context.Context) {
	for {
		m.readBoard(ctx)
		m.mx.Lock()
		host := m.host
		m.mx.Unlock()
		direct := 0
		for _, id := range host.Network().Peers() {
			if isDirectlyConnected(host, id) {
				direct++
			}
		}
		next := boardReadInterval
		if direct < boardEnoughPeers {
			next = boardRetryInterval
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (m *Mainline) writeBoard(ctx context.Context, rec peerRecord) error {
	hour := time.Now().Unix() / int64(time.Hour/time.Second)
	slot := boardSlot(warpnet.WarpPeerID(rec.ID), hour)
	return put(ctx, m.server, m.boardKey, m.boardSalt(hour, slot), rec, recordMaxAge)
}

func (m *Mainline) readBoard(ctx context.Context) int {
	m.mx.Lock()
	server, host := m.server, m.host
	m.mx.Unlock()
	self := host.ID()
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))
	hour := time.Now().Unix() / int64(time.Hour/time.Second)

	var (
		mx    sync.Mutex
		wg    sync.WaitGroup
		peers = make(map[warpnet.WarpPeerID]warpnet.WarpAddrInfo)
		sem   = make(chan struct{}, boardParallelReads)
	)
	start := time.Now()
	for _, h := range []int64{hour, hour - 1} {
		for slot := range boardSlots {
			wg.Go(func() {
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()

				lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
				found := traverse(lookupCtx, server, pub, m.boardSalt(h, slot))
				cancel()
				if found.value == nil {
					return
				}
				for _, rec := range found.value.records {
					id, err := rec.verify(time.Now())
					if err != nil || id == self {
						continue
					}
					mx.Lock()
					peers[id] = rec.addrInfo(id)
					mx.Unlock()
				}
			})
		}
	}
	wg.Wait()

	m.trace(traceRow{
		event: eventBoardRead, duration: time.Since(start), result: "ok",
		detail: fmt.Sprintf("peers=%d", len(peers)),
	})
	if m.handler != nil {
		for _, info := range peers {
			m.handler(info)
		}
	}
	return len(peers)
}

func (m *Mainline) boardSalt(hour int64, slot int) []byte {
	h := sha256.Sum256([]byte(m.cfg.network))
	return fmt.Appendf(nil, "warpnet/board/%x/%d/%d", h[:16], hour, slot)
}

func boardSlot(id warpnet.WarpPeerID, hour int64) int {
	h := sha256.Sum256(append([]byte(id), strconv.FormatInt(hour, 10)...))
	return int(h[0]) % boardSlots
}
