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
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	maxSearchQuery = 200

	ErrLongSearchQuery warpnet.WarpError = "The search text is too long"
)

type VoiceSearcher interface {
	SearchLocal(query string) (event.FoundVoicesResponse, error)
	SearchNetwork(query string) (event.FoundVoicesResponse, error)
	SearchOwn(query string, isLastPartial bool) (event.SearchVoicesResponse, error)
	Digests(since time.Time, cursor string) (event.VoiceDigestsResponse, error)
}

func StreamSearchVoicesHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxSearchQuery {
			return nil, ErrLongSearchQuery
		}
		if ev.IsNetwork {
			return searcher.SearchNetwork(ev.Query)
		}
		return searcher.SearchLocal(ev.Query)
	}
}

func StreamSearchOwnVoicesHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxSearchQuery {
			return nil, ErrLongSearchQuery
		}
		return searcher.SearchOwn(ev.Query, ev.IsLastPartial)
	}
}

func StreamGetVoiceDigestsHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceDigestsEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		return searcher.Digests(ev.Since, ev.Cursor)
	}
}
