/*

 Warpnet - Decentralized Social Network
 Copyright (C) 2025 Vadim Filin, https://github.com/Warp-net,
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

 WarpNet is provided "as is" without warranty of any kind, either expressed or implied.
 Use at your own risk. The maintainers shall not be liable for any damages or data loss
 resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package warpnet

import "github.com/libp2p/go-libp2p/core/peerstore"

type PeerstoreStorer interface {
	WarpBatching
	IsBlocklisted(peerId string) bool
}

type certifiedPeerstore interface {
	WarpPeerstore
	peerstore.CertifiedAddrBook
}

var _ peerstore.CertifiedAddrBook = (*persistentPeerstore)(nil)

type persistentPeerstore struct {
	certifiedPeerstore

	repo      PeerstoreStorer
	protocols peerstore.ProtoBook
}

func (ps *persistentPeerstore) GetProtocols(id WarpPeerID) ([]WarpProtocolID, error) {
	if ps.repo.IsBlocklisted(id.String()) {
		return nil, nil
	}
	return ps.protocols.GetProtocols(id)
}

func (ps *persistentPeerstore) AddProtocols(id WarpPeerID, protocols ...WarpProtocolID) error {
	return ps.protocols.AddProtocols(id, protocols...)
}

func (ps *persistentPeerstore) SetProtocols(id WarpPeerID, protocols ...WarpProtocolID) error {
	return ps.protocols.SetProtocols(id, protocols...)
}

func (ps *persistentPeerstore) RemoveProtocols(id WarpPeerID, protocols ...WarpProtocolID) error {
	return ps.protocols.RemoveProtocols(id, protocols...)
}

func (ps *persistentPeerstore) SupportsProtocols(id WarpPeerID, protocols ...WarpProtocolID) ([]WarpProtocolID, error) {
	if ps.repo.IsBlocklisted(id.String()) {
		return nil, nil
	}
	return ps.protocols.SupportsProtocols(id, protocols...)
}

func (ps *persistentPeerstore) FirstSupportedProtocol(id WarpPeerID, protocols ...WarpProtocolID) (WarpProtocolID, error) {
	if ps.repo.IsBlocklisted(id.String()) {
		return "", nil
	}
	return ps.protocols.FirstSupportedProtocol(id, protocols...)
}

func (ps *persistentPeerstore) RemovePeer(id WarpPeerID) {
	ps.certifiedPeerstore.RemovePeer(id)
	ps.protocols.RemovePeer(id)
}
