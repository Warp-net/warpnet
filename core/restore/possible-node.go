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
	"crypto/ed25519"
	"slices"

	"github.com/Warp-net/warpnet/core/identity"
)

// possibleNode is a node the account may be on: this device has its key.
type possibleNode struct {
	id         string
	key        ed25519.PrivateKey
	isReplaced bool // a change of the login and password gave the account another node
}

// possibleNodes has the running node first.
type possibleNodes []possibleNode

func newPossibleNodes(nodePrivateKeys, simpleNodePrivateKeys []ed25519.PrivateKey) (possibleNodes, error) {
	allNodePrivateKeys := slices.Concat(nodePrivateKeys, simpleNodePrivateKeys)
	ids, err := identity.ListNodeIds(allNodePrivateKeys...)
	if err != nil {
		return nil, err
	}
	nodes := make(possibleNodes, 0, len(ids))
	for i, id := range ids {
		nodes = append(nodes, possibleNode{id: id, key: allNodePrivateKeys[i], isReplaced: i > 0 && i < len(nodePrivateKeys)})
	}
	return nodes, nil
}

func (n possibleNodes) listIds() []string {
	ids := make([]string, 0, len(n))
	for _, node := range n {
		ids = append(ids, node.id)
	}
	return ids
}

func (n possibleNodes) find(id string) possibleNode {
	return n[slices.IndexFunc(n, func(node possibleNode) bool { return node.id == id })]
}
