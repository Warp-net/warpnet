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

package external

import (
	"crypto/ed25519"
	"net"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	maxRecordAddrs = 2
	recordMaxAge   = 2 * time.Hour

	natUnknown   natType = "unknown"
	natPublic    natType = "public"
	natPreserved natType = "preserved"
	natRemapped  natType = "remapped"
	natSymmetric natType = "symmetric"

	eventNATDetected     traceEvent = "nat_detected"
	eventRecordPublished traceEvent = "record_published"
	eventRecordFound     traceEvent = "record_found"
	eventBoardWritten    traceEvent = "board_written"
	eventBoardRead       traceEvent = "board_read"
	eventKnockWritten    traceEvent = "knock_written"
	eventKnockSeen       traceEvent = "knock_seen"
	eventMailboxPolled   traceEvent = "mailbox_polled"
	eventDirectDial      traceEvent = "direct_dial"
	eventPunchStart      traceEvent = "punch_start"
	eventPunchEnd        traceEvent = "punch_end"
	eventTraffic         traceEvent = "traffic"

	errRecordSignature = mainlineError("record signature is invalid")
	errRecordPeer      = mainlineError("record peer ID is invalid")
	errRecordExpired   = mainlineError("record is expired")
)

type mainlineError string

type natType string

type traceEvent string

type externalAddr struct {
	ip  net.IP
	nat natType
}

type peerRecord struct {
	ID    []byte   `bencode:"id,omitempty"`
	Addrs []string `bencode:"a"`
	NAT   natType  `bencode:"n"`
	Time  int64    `bencode:"t"`
	Sig   []byte   `bencode:"s,omitempty"`
}

type storageNode struct {
	addr  krpc.NodeAddr
	token string
}

type storedRecord struct {
	records []peerRecord
	seq     int64
}

type traversalResult struct {
	value   *storedRecord
	closest []storageNode
}

type mailboxSlot struct {
	nodes     []storageNode
	refreshed time.Time
	seq       *int64
}

type traceRow struct {
	event     traceEvent
	remote    string
	remoteNAT natType
	duration  time.Duration
	result    string
	detail    string
}

func newPeerRecord(id warpnet.WarpPeerID, addrs []warpnet.WarpAddress, nat natType, now time.Time) peerRecord {
	r := peerRecord{ID: []byte(id), NAT: nat, Time: now.UnixMilli(), Addrs: []string{}}
	for _, a := range addrs {
		if len(r.Addrs) == maxRecordAddrs {
			break
		}
		r.Addrs = append(r.Addrs, a.String())
	}
	return r
}

func (e mainlineError) Error() string {
	return "mainline: " + string(e)
}

func (r peerRecord) sign(key ed25519.PrivateKey) peerRecord {
	r.Sig = nil
	r.Sig = ed25519.Sign(key, bencode.MustMarshal(r))
	return r
}

func (r peerRecord) verify(now time.Time) (warpnet.WarpPeerID, error) {
	id := warpnet.FromBytesToPeerID(r.ID)
	if id == "" {
		return "", errRecordPeer
	}
	pub := warpnet.FromIDToPubKey(id)
	if len(pub) != ed25519.PublicKeySize {
		return "", errRecordPeer
	}
	sig := r.Sig
	r.Sig = nil
	if !ed25519.Verify(pub, bencode.MustMarshal(r), sig) {
		return "", errRecordSignature
	}
	if now.Sub(time.UnixMilli(r.Time)) > recordMaxAge {
		return "", errRecordExpired
	}
	return id, nil
}

func (r peerRecord) addrInfo(id warpnet.WarpPeerID) warpnet.WarpAddrInfo {
	info := warpnet.WarpAddrInfo{ID: id}
	for _, s := range r.Addrs {
		a, err := warpnet.NewMultiaddr(s)
		if err != nil {
			continue
		}
		info.Addrs = append(info.Addrs, a)
	}
	return info
}
