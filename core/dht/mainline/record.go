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
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/anacrolix/torrent/bencode"
)

const (
	maxRecordAddrs = 2
	recordMaxAge   = 2 * time.Hour
)

var (
	errRecordSignature = errors.New("mainline: record signature is invalid")
	errRecordPeer      = errors.New("mainline: record peer ID is invalid")
	errRecordExpired   = errors.New("mainline: record is expired")
)

type peerRecord struct {
	ID    []byte   `bencode:"id,omitempty"`
	Addrs []string `bencode:"a"`
	NAT   natType  `bencode:"n"`
	Time  int64    `bencode:"t"`
	Sig   []byte   `bencode:"s,omitempty"`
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
