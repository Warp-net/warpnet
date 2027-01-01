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
package voice

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/docker/go-units"
	"github.com/stretchr/testify/require"
)

// holders are the users who have the audio, each with a node of the same name.
type holders struct {
	Storer
	names []string
}

func (h holders) ListVoiceOwners(string) ([]string, error) { return h.names, nil }

func (h holders) FindVoiceByAudio(_, _ string) (domain.Voice, error) {
	return domain.Voice{}, database.ErrVoiceNotFound
}

func (h holders) Get(userId string) (domain.User, error) {
	if userId == "unknown" {
		return domain.User{}, database.ErrUserNotFound
	}
	return domain.User{Id: userId, NodeId: userId}, nil
}

func (h holders) GetByNodeID(nodeId string) (domain.User, error) { return h.Get(nodeId) }

func newTestDownloads(userIds ...string) *downloads {
	users := holders{names: userIds}
	return newDownloads(me, users, users)
}

// addToDownload adds a chunk and tells whether it was taken.
func addToDownload(t *testing.T, ds *downloads, nodeId string, request event.GetVoiceAudioEvent, answer []byte) bool {
	t.Helper()
	isAdded, _, err := ds.addChunk(nodeId, request, answer)
	require.NoError(t, err)
	return isAdded
}

func answerWithChunk(t *testing.T, chunk event.VoiceAudioResponse) []byte {
	t.Helper()
	answer, err := json.Marshal(chunk)
	require.NoError(t, err)
	return answer
}

// requestAll asks the nodes for the audio they have until it is whole or an error comes.
func requestAll(t *testing.T, ds *downloads, key string, nodes map[string][]byte) (asked []string, whole []byte, err error) {
	t.Helper()
	for {
		nodeId, request, err := ds.ChooseSource("unknown", key)
		if err != nil {
			return asked, nil, err
		}
		asked = append(asked, nodeId)
		chunk, err := readAudioChunk(nodes[nodeId], request.Offset)
		if err != nil {
			ds.SkipSource(nodeId, key, warpnet.ErrNodeIsOffline)
			continue
		}
		_, whole, err := ds.addChunk(nodeId, request, answerWithChunk(t, chunk))
		if err != nil || whole != nil {
			return asked, whole, err
		}
	}
}

func TestDownloads_PutsTogetherAndForgets(t *testing.T) {
	ds, data := newTestDownloads(me, "away", "b"), newTestAudio(5*units.MiB)
	key := audio.HashData(data)
	_, isReady, err := ds.readAudio(key, 0)
	require.NoError(t, err)
	require.False(t, isReady)

	asked, whole, err := requestAll(t, ds, key, map[string][]byte{"b": data})
	require.NoError(t, err)
	require.Equal(t, data, whole)
	require.Equal(t, []string{"away", "b", "b", "b", "b"}, asked)
	var heard []byte
	for len(heard) < len(data) {
		chunk, isReady, err := ds.readAudio(key, int64(len(heard)))
		require.NoError(t, err)
		require.True(t, isReady)
		heard = append(heard, chunk.Data...)
	}
	require.Equal(t, data, heard)
	require.Zero(t, ds.active.Len())
}

func TestDownloads_WhyNobodyGaveTheAudio(t *testing.T) {
	_, _, err := newTestDownloads(me).ChooseSource(me, "key")
	require.ErrorIs(t, err, ErrNoHolders)
	_, _, err = newTestDownloads().ChooseSource("unknown", "key")
	require.ErrorIs(t, err, database.ErrUserNotFound)

	ds := newTestDownloads("busy", "away")
	busy, err := json.Marshal(event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"})
	require.NoError(t, err)
	for range 2 {
		nodeId, request, err := ds.ChooseSource("unknown", "key")
		require.NoError(t, err)
		require.Equal(t, "busy", nodeId)
		require.False(t, addToDownload(t, ds, nodeId, request, busy))
		nodeId, _, err = ds.ChooseSource("unknown", "key")
		require.NoError(t, err)
		require.Equal(t, "away", nodeId)
		ds.SkipSource(nodeId, "key", warpnet.ErrNodeIsOffline)
		_, _, err = ds.ChooseSource("unknown", "key")
		require.ErrorIs(t, err, ErrNodeBusy)
	}
	_, _, err = requestAll(t, newTestDownloads("away"), "key", nil)
	require.ErrorIs(t, err, ErrOwnerOffline)
}

func TestDownloads_MalformedChunksAreSkipped(t *testing.T) {
	for name, chunk := range map[string]event.VoiceAudioResponse{
		"empty":     {Size: 10},
		"gap":       {Size: 10, Offset: 5, Data: []byte("x")},
		"too long":  {Size: 1, Data: []byte("xx")},
		"too large": {Size: audio.MaxSize + 1, Data: []byte("x")},
	} {
		ds := newTestDownloads("a")
		nodeId, request, err := ds.ChooseSource(me, "key")
		require.NoError(t, err)
		require.False(t, addToDownload(t, ds, nodeId, request, answerWithChunk(t, chunk)))
		_, _, err = ds.ChooseSource(me, "key")
		require.ErrorIs(t, err, errBadAudioChunk, name)
	}
	_, _, err := newTestDownloads().readAudio("key", -1)
	require.ErrorIs(t, err, ErrBadOffset)
}

func TestDownloads_NodeRepeatingAnOldChunkIsSkipped(t *testing.T) {
	ds, data := newTestDownloads("a"), newTestAudio(units.MiB)
	first, err := readAudioChunk(data, 0)
	require.NoError(t, err)
	for _, isTaken := range []bool{true, false} {
		nodeId, request, err := ds.ChooseSource(me, "key")
		require.NoError(t, err)
		require.Equal(t, isTaken, addToDownload(t, ds, nodeId, request, answerWithChunk(t, first)))
	}
	_, _, err = ds.ChooseSource(me, "key")
	require.ErrorIs(t, err, errBadAudioChunk)
}

func TestDownloads_LiarIsBannedAndTrustedLast(t *testing.T) {
	ds, data := newTestDownloads("liar", "honest"), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	nodes := map[string][]byte{"liar": forged, "honest": data}
	_, _, err := requestAll(t, ds, key, nodes)
	require.ErrorIs(t, err, ErrReplaced)
	asked, _, err := requestAll(t, ds, key, nodes)
	require.NoError(t, err)
	require.NotContains(t, asked, "liar")
	nodeId, _, err := ds.ChooseSource(me, "other")
	require.NoError(t, err)
	require.Equal(t, "honest", nodeId)
}

func TestDownloads_AfterAMixedReplacementOneNodeIsAsked(t *testing.T) {
	ds, data := newTestDownloads("liar", "honest"), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	nodes := map[string][]byte{"liar": forged[:firstChunkSize], "honest": data}
	first, err := readAudioChunk(forged, 0)
	require.NoError(t, err)
	_, request, err := ds.ChooseSource(me, key)
	require.NoError(t, err)
	require.True(t, addToDownload(t, ds, "liar", request, answerWithChunk(t, first)))
	_, whole, err := requestAll(t, ds, key, nodes)
	require.ErrorIs(t, err, ErrReplaced)

	for err != nil {
		require.True(t, errors.Is(err, ErrReplaced))
		_, whole, err = requestAll(t, ds, key, nodes)
	}
	require.Equal(t, data, whole)
}

func TestDownloads_TwoBrokenNodesDoNotKeepItGoing(t *testing.T) {
	ds, data := newTestDownloads("a", "b"), newTestAudio(units.MiB)
	first, err := readAudioChunk(data, 0)
	require.NoError(t, err)
	ds.get("key").isFromOneNode = true
	for range 10 {
		nodeId, request, err := ds.ChooseSource(me, "key")
		if err != nil {
			require.ErrorIs(t, err, ErrOwnerOffline)
			return
		}
		if request.Offset == 0 {
			require.True(t, addToDownload(t, ds, nodeId, request, answerWithChunk(t, first)))
			continue
		}
		ds.SkipSource(nodeId, "key", warpnet.ErrNodeIsOffline)
	}
	t.Fatal("the nodes are asked in circles")
}
