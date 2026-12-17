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
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	log "github.com/sirupsen/logrus"
)

const (
	knockSlots             = 4
	mailboxPollInterval    = 20 * time.Second
	mailboxRefreshInterval = 10 * time.Minute
	mailboxPollNodes       = 3
)

type mailboxSlot struct {
	nodes     []storageNode
	refreshed time.Time
	seq       *int64
}

func (m *Mainline) runMailbox(ctx context.Context) {
	ticker := time.NewTicker(mailboxPollInterval)
	defer ticker.Stop()
	for {
		for _, knock := range m.pollMailbox(ctx) {
			go func() {
				if err := m.answerKnock(ctx, knock); err != nil {
					log.Debugf("mainline: answer knock: %v", err)
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Mainline) writeKnock(ctx context.Context, to warpnet.WarpPeerID) error {
	m.mx.Lock()
	server, host, ext := m.server, m.host, m.external
	m.mx.Unlock()

	rec := newPeerRecord(host.ID(), ownAddrs(host, ext), ext.nat, time.Now())
	rec = rec.sign(m.privKey)
	slot := int(sha256.Sum256([]byte(host.ID()))[0]) % knockSlots
	return put(ctx, server, m.boardKey, m.knockSalt(to, slot), rec, initiatorWindow)
}

func (m *Mainline) pollMailbox(ctx context.Context) []peerRecord {
	m.mx.Lock()
	server, host := m.server, m.host
	m.mx.Unlock()
	if server.NumNodes() < minTableNodes {
		return nil
	}
	self := host.ID()
	pub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))

	var knocks []peerRecord
	for slot := range knockSlots {
		salt := m.knockSalt(self, slot)
		m.mx.Lock()
		st := m.mailbox[slot]
		m.mx.Unlock()

		var (
			value storedRecord
			ok    bool
		)
		if len(st.nodes) == 0 || time.Since(st.refreshed) > mailboxRefreshInterval {
			lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
			found := traverse(lookupCtx, server, pub, salt)
			cancel()
			st.nodes = found.closest[:min(len(found.closest), mailboxPollNodes)]
			if len(st.nodes) == mailboxPollNodes {
				st.refreshed = time.Now()
			}
			if found.value != nil {
				value, ok = *found.value, true
			}
		} else {
			value, ok = getFrom(ctx, server, st.nodes, pub, salt, st.seq)
		}
		if ok {
			st.seq = &value.seq
			knocks = append(knocks, value.records...)
		}
		m.mx.Lock()
		m.mailbox[slot] = st
		m.mx.Unlock()
	}
	return knocks
}

func (m *Mainline) answerKnock(ctx context.Context, knock peerRecord) error {
	id, err := knock.verify(time.Now())
	if err != nil {
		return err
	}
	knockedAt := time.UnixMilli(knock.Time)
	if time.Since(knockedAt) > initiatorWindow {
		return nil
	}
	key := id.String() + "/" + strconv.FormatInt(knock.Time, 10)
	if m.seen.Contains(key) {
		return nil
	}
	m.seen.Add(key, struct{}{})

	info := knock.addrInfo(id)
	m.trace(traceRow{
		event: eventKnockSeen, remote: id.String(), remoteNAT: knock.NAT,
		duration: time.Since(knockedAt), result: "ok", detail: fmt.Sprint(knock.Addrs),
	})
	m.mx.Lock()
	host := m.host
	m.mx.Unlock()
	host.Peerstore().AddAddrs(id, info.Addrs, responderWindow)
	return m.punch(ctx, info, knock.NAT, responderWindow)
}

func (m *Mainline) knockSalt(to warpnet.WarpPeerID, slot int) []byte {
	h := sha256.Sum256([]byte(m.cfg.network + "/" + string(to)))
	return fmt.Appendf(nil, "warpnet/knock/%x/%d", h[:20], slot)
}
