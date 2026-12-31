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
package database

import (
	"testing"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/stretchr/testify/require"
)

func TestVoiceRepo_Digests(t *testing.T) {
	repo := newVoiceRepo(t)
	require.Error(t, repo.SetDigest("", []byte("x"), time.Hour))
	for _, nodeId := range []string{"c", "a", "b"} {
		require.NoError(t, repo.SetDigest(nodeId, []byte(nodeId+"-digest"), time.Hour))
	}

	first, next, err := repo.ListDigests("", nil, 10)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("a-digest"), []byte("b-digest")}, first)
	require.Equal(t, "b", next)
	rest, next, err := repo.ListDigests(next, nil, 10)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("c-digest")}, rest)
	require.Equal(t, local_store.EndCursor, next)

	wanted, _, err := repo.ListDigests("", func(nodeId string) bool { return nodeId == "b" }, 100)
	require.NoError(t, err)
	require.Equal(t, [][]byte{[]byte("b-digest")}, wanted)

	require.NoError(t, repo.DeleteDigest("b"))
	left, _, err := repo.ListDigests("", nil, 100)
	require.NoError(t, err)
	require.Len(t, left, 2)
}

func TestVoiceRepo_KnownVoices(t *testing.T) {
	repo := newVoiceRepo(t)
	_, err := repo.AddVoice(domain.Voice{Id: "m1", UserId: "me", Title: "Mine", AudioKey: "1"})
	require.NoError(t, err)
	require.NoError(t, repo.SetForeignVoices("friend", 0, []domain.Voice{{Id: "f1", UserId: "friend", Title: "Hers", AudioKey: "2"}}))

	voices, err := repo.ListKnownVoices()
	require.NoError(t, err)
	titles := map[string]string{}
	for _, voice := range voices {
		titles[voice.Title] = voice.UserId
	}
	require.Equal(t, map[string]string{"Mine": "me", "Hers": "friend"}, titles)
}
