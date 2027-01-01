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

package voice

import (
	"errors"
	"slices"

	"github.com/Warp-net/warpnet/core/warpnet"
)

const ErrNoHolders warpnet.WarpError = "voices: no node has this audio"

// sources are the nodes that one audio is downloaded from.
type sources struct {
	last    string
	used    []string
	failed  []string
	banned  []string
	lastErr error
	isOnly  bool // after a replaced audio everything is taken from one node, to find the liar
}

// choose returns an empty id when every node has failed. Those that replaced another audio go last.
func (s *sources) choose(nodeIds []string, isDistrusted func(nodeId string) bool) (nodeId string) {
	for _, id := range append([]string{s.last}, nodeIds...) {
		if id == "" || slices.Contains(s.failed, id) || slices.Contains(s.banned, id) {
			continue
		}
		if !isDistrusted(id) {
			return id
		}
		if nodeId == "" {
			nodeId = id
		}
	}
	return nodeId
}

// isMixedWith tells that the node would go on with the audio of another one, which hides the liar.
func (s *sources) isMixedWith(nodeId string) bool {
	return s.isOnly && s.last != "" && s.last != nodeId
}

func (s *sources) use(nodeId string) {
	s.last = nodeId
	if !s.isOnly {
		s.failed = nil
	}
	if !slices.Contains(s.used, nodeId) {
		s.used = append(s.used, nodeId)
	}
}

// fail leaves the node out until the others have been asked.
func (s *sources) fail(nodeId string, reason error) {
	if errors.Is(reason, warpnet.ErrNodeIsOffline) {
		reason = ErrOwnerOffline
	}
	if len(s.failed) == 0 || !errors.Is(s.lastErr, ErrNodeBusy) {
		s.lastErr = reason // that a node is busy tells more than that another one is away
	}
	s.failed = append(s.failed, nodeId)
}

// giveUp tells why nobody has given the audio, and lets all the nodes be asked again.
func (s *sources) giveUp() error {
	if len(s.failed) == 0 {
		return ErrNoHolders
	}
	s.failed = nil
	return s.lastErr
}

// restart forgets who gave the chunks, but not who failed.
func (s *sources) restart() {
	s.last, s.used = "", nil
}

// banLiar finds who replaced the audio. Among several nodes nobody can be blamed yet.
func (s *sources) banLiar() (nodeId string) {
	s.isOnly = true
	if len(s.used) != 1 {
		return ""
	}
	nodeId = s.used[0]
	s.banned = append(s.banned, nodeId)
	return nodeId
}
