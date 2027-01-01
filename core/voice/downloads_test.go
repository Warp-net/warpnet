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
	"testing"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/stretchr/testify/require"
)

// haveAudio are the users who have the audio, each with a node of the same name.
type haveAudio struct {
	CopyStorer
	userIds []string
}

func (h haveAudio) ListOthersByAudio(string) ([]string, error) { return h.userIds, nil }

func (h haveAudio) FindVoiceByAudio(_, _ string) (domain.Voice, error) {
	return domain.Voice{}, database.ErrVoiceNotFound
}

func (h haveAudio) Get(userId string) (domain.User, error) {
	if userId == "unknown" {
		return domain.User{}, database.ErrUserNotFound
	}
	return domain.User{Id: userId, NodeId: userId}, nil
}

func (h haveAudio) GetByNodeID(nodeId string) (domain.User, error) { return h.Get(nodeId) }

func newTestDownloads(userIds ...string) *downloads {
	users := haveAudio{userIds: userIds}
	return newDownloads(newHolders(me, users, users), newCopiedVoices(me, users))
}

// requestAll asks the nodes for the audio they have until it is whole or an error comes.
func requestAll(t *testing.T, ds *downloads, key string, nodes map[string][]byte) (asked []string, err error) {
	t.Helper()
	for {
		request, err := ds.NextRequest("unknown", key)
		if err != nil {
			return asked, err
		}
		asked = append(asked, request.NodeId)
		chunk, err := readAudioChunk(nodes[request.NodeId], request.Event.Offset)
		if err != nil {
			ds.FailRequest(request, warpnet.ErrNodeIsOffline)
			continue
		}
		isWhole, err := ds.AddResponse(request, marshal(t, chunk))
		if err != nil || isWhole {
			return asked, err
		}
	}
}

func readAll(t *testing.T, ds *downloads, key string) (data []byte) {
	t.Helper()
	for {
		chunk, err := ds.read(key, int64(len(data)))
		require.NoError(t, err)
		data = append(data, chunk.Data...)
		if int64(len(data)) == chunk.Size {
			return data
		}
	}
}

func TestDownloads_PutsTogetherAndForgets(t *testing.T) {
	ds, data := newTestDownloads(me, "away", "b"), newTestAudio(5*units.MiB)
	key := audio.HashData(data)
	_, err := ds.read(key, 0)
	require.ErrorIs(t, err, ErrNotDownloaded)
	_, err = ds.read(key, -1)
	require.ErrorIs(t, err, ErrBadOffset)

	asked, err := requestAll(t, ds, key, map[string][]byte{"b": data})
	require.NoError(t, err)
	require.Equal(t, []string{"away", "b", "b", "b", "b"}, asked)
	require.Equal(t, data, readAll(t, ds, key))
	require.Zero(t, ds.active.Len())
}

func TestDownloads_WhyNobodyGaveTheAudio(t *testing.T) {
	_, err := newTestDownloads(me).NextRequest(me, "key")
	require.ErrorIs(t, err, ErrNoHolders)
	_, err = newTestDownloads().NextRequest("unknown", "key")
	require.ErrorIs(t, err, database.ErrUserNotFound)

	ds := newTestDownloads("busy", "away")
	busy := marshal(t, event.ResponseError{Code: event.RateLimitErrorCode, Message: "slow down"})
	for range 2 {
		request, err := ds.NextRequest("unknown", "key")
		require.NoError(t, err)
		require.Equal(t, "busy", request.NodeId)
		_, err = ds.AddResponse(request, busy)
		require.NoError(t, err)
		request, err = ds.NextRequest("unknown", "key")
		require.NoError(t, err)
		require.Equal(t, "away", request.NodeId)
		ds.FailRequest(request, warpnet.ErrNodeIsOffline)
		_, err = ds.NextRequest("unknown", "key")
		require.ErrorIs(t, err, ErrNodeBusy)
	}
	_, err = requestAll(t, newTestDownloads("away"), "key", nil)
	require.ErrorIs(t, err, ErrOwnerOffline)
}

func TestDownloads_NodesWithWrongChunksAreSkipped(t *testing.T) {
	for name, chunk := range map[string]event.VoiceAudioResponse{
		"empty":     {Size: 10},
		"gap":       {Size: 10, Offset: 5, Data: []byte("x")},
		"too long":  {Size: 1, Data: []byte("xx")},
		"too large": {Size: audio.MaxSize + 1, Data: []byte("x")},
	} {
		ds := newTestDownloads("a")
		request, err := ds.NextRequest(me, "key")
		require.NoError(t, err)
		_, err = ds.AddResponse(request, marshal(t, chunk))
		require.NoError(t, err)
		_, err = ds.NextRequest(me, "key")
		require.ErrorIs(t, err, errBadAudioChunk, name)
	}

	ds, first := newTestDownloads("repeats the old chunk"), event.VoiceAudioResponse{Size: 10, Data: []byte("x")}
	for range 2 {
		request, err := ds.NextRequest(me, "key")
		require.NoError(t, err)
		_, err = ds.AddResponse(request, marshal(t, first))
		require.NoError(t, err)
	}
	_, err := ds.NextRequest(me, "key")
	require.ErrorIs(t, err, errBadAudioChunk)
}

func TestDownloads_LiarIsBannedAndTrustedLast(t *testing.T) {
	ds, data := newTestDownloads("liar", "honest"), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	nodes := map[string][]byte{"liar": forged, "honest": data}
	_, err := requestAll(t, ds, key, nodes)
	require.ErrorIs(t, err, ErrReplaced)
	asked, err := requestAll(t, ds, key, nodes)
	require.NoError(t, err)
	require.NotContains(t, asked, "liar")
	request, err := ds.NextRequest(me, "other")
	require.NoError(t, err)
	require.Equal(t, "honest", request.NodeId)
}

func TestDownloads_AfterAMixedReplacementOneNodeIsAsked(t *testing.T) {
	ds, data := newTestDownloads("liar", "honest"), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	nodes := map[string][]byte{"liar": forged[:firstChunkSize], "honest": data}
	first, err := readAudioChunk(forged, 0)
	require.NoError(t, err)
	request, err := ds.NextRequest(me, key)
	require.NoError(t, err)
	_, err = ds.AddResponse(request, marshal(t, first))
	require.NoError(t, err)
	_, err = requestAll(t, ds, key, nodes)
	require.ErrorIs(t, err, ErrReplaced)
	for err != nil {
		require.ErrorIs(t, err, ErrReplaced)
		_, err = requestAll(t, ds, key, nodes)
	}
	require.Equal(t, data, readAll(t, ds, key))
}

func TestDownloads_TwoBrokenNodesDoNotKeepItGoing(t *testing.T) {
	ds, data := newTestDownloads("a", "b"), newTestAudio(units.MiB)
	first, err := readAudioChunk(data, 0)
	require.NoError(t, err)
	ds.get("key").sources.isOnly = true
	for range 10 {
		request, err := ds.NextRequest(me, "key")
		if err != nil {
			require.ErrorIs(t, err, ErrOwnerOffline)
			return
		}
		if request.Event.Offset == 0 {
			_, err := ds.AddResponse(request, marshal(t, first))
			require.NoError(t, err)
			continue
		}
		ds.FailRequest(request, warpnet.ErrNodeIsOffline)
	}
	t.Fatal("the nodes are asked in circles")
}
