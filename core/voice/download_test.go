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
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/stretchr/testify/require"
)

func addAll(ds *Downloads, key, nodeId string, data []byte) error {
	for {
		offset := ds.GetNextOffset(key, nodeId)
		chunk, err := readAudioChunk(data, offset)
		if err != nil {
			return err
		}
		if err := ds.Add(key, nodeId, chunk); err != nil {
			return err
		}
		if offset+int64(len(chunk.Data)) == int64(len(data)) {
			return nil
		}
	}
}

func readAll(t *testing.T, ds *Downloads, key string) (data []byte) {
	t.Helper()
	for {
		chunk, isReady, err := ds.Read(key, int64(len(data)))
		require.NoError(t, err)
		require.True(t, isReady)
		data = append(data, chunk.Data...)
		if int64(len(data)) == chunk.Size {
			return data
		}
	}
}

func TestDownloads_PutsTogetherAndForgets(t *testing.T) {
	ds, data := NewDownloads(), newTestAudio(5*units.MiB)
	key := audio.HashData(data)
	_, isReady, err := ds.Read(key, 0)
	require.NoError(t, err)
	require.False(t, isReady)

	first, err := readAudioChunk(data, 0)
	require.NoError(t, err)
	require.NoError(t, ds.Add(key, "a", first))
	require.NoError(t, ds.Add(key, "b", first))
	require.Equal(t, int64(firstChunkSize), ds.GetNextOffset(key, "b"))
	require.Equal(t, []string{"a", "b"}, ds.OrderSources(key, []string{"", "b", "a", "b"}))
	require.NoError(t, addAll(ds, key, "b", data))
	require.Equal(t, data, readAll(t, ds, key))
	require.Zero(t, ds.active.Len())
}

func TestDownloads_RefusesMalformedChunks(t *testing.T) {
	ds := NewDownloads()
	for name, chunk := range map[string]event.VoiceAudioResponse{
		"empty":     {Size: 10},
		"gap":       {Size: 10, Offset: 5, Data: []byte("x")},
		"too long":  {Size: 1, Data: []byte("xx")},
		"too large": {Size: audio.MaxSize + 1, Data: []byte("x")},
	} {
		require.ErrorIs(t, ds.Add("key", "a", chunk), errBadAudioChunk, name)
	}
	_, _, err := ds.Read("key", -1)
	require.ErrorIs(t, err, ErrBadOffset)
}

func TestDownloads_ReplacedAudioIsTakenFromAnotherNode(t *testing.T) {
	ds, data := NewDownloads(), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	require.ErrorIs(t, addAll(ds, key, "liar", forged), ErrReplaced)
	require.Equal(t, []string{"honest"}, ds.OrderSources(key, []string{"liar", "honest"}))
	require.Equal(t, []string{"honest", "liar"}, ds.OrderSources("other", []string{"liar", "honest"}))
	require.NoError(t, addAll(ds, key, "honest", data))
	require.Equal(t, data, readAll(t, ds, key))
}

func TestDownloads_AfterAMixedReplacementOneNodeIsAsked(t *testing.T) {
	ds, data := NewDownloads(), newTestAudio(units.MiB)
	forged := bytes.Clone(data)
	forged[0] ^= 1
	key := audio.HashData(data)
	first, err := readAudioChunk(forged, 0)
	require.NoError(t, err)
	require.NoError(t, ds.Add(key, "liar", first))
	require.ErrorIs(t, addAll(ds, key, "honest", data), ErrReplaced)
	require.Len(t, ds.OrderSources(key, []string{"liar", "honest"}), 2)

	require.NoError(t, ds.Add(key, "liar", first))
	require.Zero(t, ds.GetNextOffset(key, "honest"))
	require.NoError(t, addAll(ds, key, "honest", data))
	require.Equal(t, data, readAll(t, ds, key))
}
