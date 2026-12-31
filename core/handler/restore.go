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

package handler

import (
	"sync/atomic"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	errAccountRestored = warpnet.WarpError("the account is already on this node")
	errRestoreRunning  = warpnet.WarpError("a restore is already running on this node")
)

type RestoreAuthStorer interface {
	GetOwner() domain.Owner
}

type AccountRestorer interface {
	FindCandidates(ev event.RestoreEvent) (event.RestoreResponse, error)
	RestoreAccount(ev event.RestoreEvent) (event.RestoreResponse, error)
	RestoreMissingContent(ev event.RestoreEvent) (event.RestoreResponse, error)
}

// StreamRestoreHandler finds the accounts this one may be, and with a UserId
// restores it, or completes it when it is already the owner here.
func StreamRestoreHandler(authRepo RestoreAuthStorer, restorer AccountRestorer) warpnet.WarpHandlerFunc {
	var isRestoring atomic.Bool
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.RestoreEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		ownerId := authRepo.GetOwner().UserId
		if ownerId != "" && ev.UserId != ownerId {
			return nil, errAccountRestored
		}

		// one restore at a time
		if !isRestoring.CompareAndSwap(false, true) {
			return nil, errRestoreRunning
		}
		defer isRestoring.Store(false)

		switch {
		case ownerId != "":
			return restorer.RestoreMissingContent(ev)
		case ev.UserId != "":
			return restorer.RestoreAccount(ev)
		default:
			return restorer.FindCandidates(ev)
		}
	}
}
