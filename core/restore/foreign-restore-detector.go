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

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package restore

import (
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	detectInterval = 10 * time.Second
	askedPeersTTL  = 5 * time.Minute
	askedPeersSize = 4096
)

type OwnerStorer interface {
	Get(userId string) (domain.User, error)
	GetByNodeID(nodeId string) (domain.User, error)
	UpdateNodeId(userId, oldNodeId string, user domain.User) (domain.User, error)
}

type OwnerIdentity interface {
	IsNodeIdChangedElsewhere(own, claimed domain.User) bool
}

type ConnectedPeers interface {
	Peers() []warpnet.WarpPeerID
}

type Notifier interface {
	Add(n domain.Notification) error
}

// ForeignRestoreDetector warns the owner that another device restored the account. The
// node of that device is a peer this node knows no user of, so only such peers are
// asked for the owner's record.
type ForeignRestoreDetector struct {
	ownerId    string
	userRepo   OwnerStorer
	identity   OwnerIdentity
	connected  ConnectedPeers
	requester  *memberRequester
	notifier   Notifier
	askedPeers *expirable.LRU[warpnet.WarpPeerID, struct{}]

	stop      chan struct{}
	closeOnce sync.Once
	loop      sync.WaitGroup
}

func NewForeignRestoreDetector(
	ownerId string,
	userRepo OwnerStorer,
	connected ConnectedPeers,
	streamer NodeStreamer,
	notifier Notifier,
) *ForeignRestoreDetector {
	return &ForeignRestoreDetector{
		ownerId:    ownerId,
		userRepo:   userRepo,
		identity:   identity.NewIdentity(userRepo),
		connected:  connected,
		requester:  &memberRequester{streamer: streamer},
		notifier:   notifier,
		askedPeers: expirable.NewLRU[warpnet.WarpPeerID, struct{}](askedPeersSize, nil, askedPeersTTL),
		stop:       make(chan struct{}),
	}
}

// Start looks for a foreign restore until it finds one or Close is called.
func (d *ForeignRestoreDetector) Start() {
	d.loop.Go(d.run)
}

func (d *ForeignRestoreDetector) Close() {
	d.closeOnce.Do(func() { close(d.stop) })
	d.loop.Wait()
}

func (d *ForeignRestoreDetector) run() {
	ticker := time.NewTicker(detectInterval)
	defer ticker.Stop()

	isDetected := false
	for {
		select {
		case <-d.stop:
			return
		case <-ticker.C:
			isDetected = isDetected || d.isRestoredElsewhere()
			if !isDetected {
				continue
			}
			err := d.notifyOwner()
			if err == nil {
				return
			}
			log.Warnf("restore: notify of a foreign restore: %v", err)
		}
	}
}

func (d *ForeignRestoreDetector) isRestoredElsewhere() bool {
	for _, peerId := range d.connected.Peers() {
		if d.isStopped() {
			return false
		}
		if d.askedPeers.Contains(peerId) {
			continue
		}
		nodeId := peerId.String()
		if _, err := d.userRepo.GetByNodeID(nodeId); err == nil {
			continue
		}
		d.askedPeers.Add(peerId, struct{}{})

		var claimed domain.User
		request := event.GetUserEvent{UserId: d.ownerId}
		if err := d.requester.request(nodeId, event.PUBLIC_GET_USER, request, &claimed); err != nil {
			log.Debugf("restore: ask %s for the owner's record: %v", nodeId, err)
			continue
		}
		own, err := d.userRepo.Get(d.ownerId)
		if err != nil {
			log.Warnf("restore: get owner %s: %v", d.ownerId, err)
			continue
		}
		if d.identity.IsNodeIdChangedElsewhere(own, claimed) {
			return true
		}
	}
	return false
}

func (d *ForeignRestoreDetector) notifyOwner() error {
	return d.notifier.Add(domain.Notification{
		Type:        domain.NotificationAccountRestoredType,
		Text:        "Your account was restored on another device. If it was not you, someone has your login and password or your recovery phrase: change your login and password on this device now to take the account back",
		RecepientId: d.ownerId,
	})
}

func (d *ForeignRestoreDetector) isStopped() bool {
	select {
	case <-d.stop:
		return true
	default:
		return false
	}
}
