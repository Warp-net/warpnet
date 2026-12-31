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

//nolint:all
package handler

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/stretchr/testify/require"
)

type searcherDouble struct {
	calls  []string
	since  time.Time
	cursor string
}

func (s *searcherDouble) answer(kind, query string) (event.FoundVoicesResponse, error) {
	s.calls = append(s.calls, kind+": "+query)
	return event.FoundVoicesResponse{Near: []domain.Voice{{Title: kind}}}, nil
}

func (s *searcherDouble) SearchLocal(query string) (event.FoundVoicesResponse, error) {
	return s.answer("local", query)
}

func (s *searcherDouble) SearchNetwork(query string) (event.FoundVoicesResponse, error) {
	return s.answer("network", query)
}

func (s *searcherDouble) SearchOwn(query string, isLastPartial bool) (event.SearchVoicesResponse, error) {
	_, err := s.answer("own", fmt.Sprint(query, " ", isLastPartial))
	return event.SearchVoicesResponse{}, err
}

func (s *searcherDouble) Digests(since time.Time, cursor string) (event.VoiceDigestsResponse, error) {
	s.since, s.cursor = since, cursor
	return event.VoiceDigestsResponse{Cursor: event.EndCursor}, nil
}

func TestSearchVoicesHandlers(t *testing.T) {
	searcher := &searcherDouble{}
	h := StreamSearchVoicesHandler(searcher)
	_, err := h(marshal(t, event.SearchVoicesEvent{Query: "маяк"}), ownStream())
	require.NoError(t, err)
	_, err = h(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsNetwork: true}), ownStream())
	require.NoError(t, err)
	_, err = StreamSearchOwnVoicesHandler(searcher)(marshal(t, event.SearchVoicesEvent{Query: "маяк", IsLastPartial: true}), strangerStream())
	require.NoError(t, err)
	require.Equal(t, []string{"local: маяк", "network: маяк", "own: маяк true"}, searcher.calls)

	long := marshal(t, event.SearchVoicesEvent{Query: strings.Repeat("я", 201)})
	_, err = h(long, ownStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)
	_, err = StreamSearchOwnVoicesHandler(searcher)(long, strangerStream())
	require.ErrorIs(t, err, ErrLongSearchQuery)

	since := time.Now().UTC()
	_, err = StreamGetVoiceDigestsHandler(searcher)(marshal(t, event.GetVoiceDigestsEvent{Since: since, Cursor: "node"}), strangerStream())
	require.NoError(t, err)
	require.True(t, since.Equal(searcher.since))
	require.Equal(t, "node", searcher.cursor)
}
