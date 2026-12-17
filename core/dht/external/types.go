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

	"github.com/anacrolix/dht/v2/krpc"
	"github.com/anacrolix/torrent/bencode"
)

const (
	maxRecordAddrs  = 2
	recordMaxAge    = 2 * time.Hour
	recordSigDomain = "warpnet/mainline/record:"

	natUnknown   natType = "unknown"
	natPublic    natType = "public"
	natPreserved natType = "preserved"
	natRemapped  natType = "remapped"
	natSymmetric natType = "symmetric"

	eventNATDetected     mainlineEvent = "nat_detected"
	eventRecordPublished mainlineEvent = "record_published"
	eventRecordFound     mainlineEvent = "record_found"
	eventBoardWritten    mainlineEvent = "board_written"
	eventBoardRead       mainlineEvent = "board_read"
	eventKnockWritten    mainlineEvent = "knock_written"
	eventKnockSeen       mainlineEvent = "knock_seen"
	eventMailboxPolled   mainlineEvent = "mailbox_polled"
	eventTraffic         mainlineEvent = "traffic"

	errRecordSignature = mainlineError("record signature is invalid")
	errRecordKey       = mainlineError("record key is invalid")
	errRecordExpired   = mainlineError("record is expired")
)

type mainlineError string

type natType string

type mainlineEvent string

type externalAddr struct {
	ip  net.IP
	nat natType
}

type Peer struct {
	Key         ed25519.PublicKey
	Addrs       []string
	IsPunchable bool
}

type peerRecord struct {
	Key   []byte   `bencode:"k"`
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

type logEntry struct {
	event     mainlineEvent
	remote    string
	remoteNAT natType
	duration  time.Duration
	result    string
	detail    string
}

func newPeerRecord(key ed25519.PublicKey, addrs []string, nat natType, now time.Time) peerRecord {
	return peerRecord{Key: key, NAT: nat, Time: now.UnixMilli(), Addrs: addrs[:min(len(addrs), maxRecordAddrs)]}
}

func (e mainlineError) Error() string {
	return "mainline: " + string(e)
}

func (r peerRecord) sign(key ed25519.PrivateKey) peerRecord {
	r.Sig = nil
	r.Sig = ed25519.Sign(key, append([]byte(recordSigDomain), bencode.MustMarshal(r)...))
	return r
}

func (r peerRecord) verify(now time.Time) error {
	if len(r.Key) != ed25519.PublicKeySize {
		return errRecordKey
	}
	sig := r.Sig
	r.Sig = nil
	if !ed25519.Verify(r.Key, append([]byte(recordSigDomain), bencode.MustMarshal(r)...), sig) {
		return errRecordSignature
	}
	if now.Sub(time.UnixMilli(r.Time)) > recordMaxAge {
		return errRecordExpired
	}
	return nil
}

func (r peerRecord) peer(own natType) Peer {
	return Peer{Key: ed25519.PublicKey(r.Key), Addrs: r.Addrs, IsPunchable: own.isPunchableWith(r.NAT)}
}

func (n natType) isPunchableWith(remote natType) bool {
	switch {
	case n == natSymmetric:
		return remote == natPublic
	case remote == natSymmetric:
		return n == natPublic
	}
	return true
}
