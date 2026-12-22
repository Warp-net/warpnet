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

package stream

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type readStreamerFunc func(nodeId string, path WarpRoute, data any) ([]byte, error)

func (f readStreamerFunc) GenericStream(nodeId string, path WarpRoute, data any) ([]byte, error) {
	return f(nodeId, path, data)
}

func slowPeer(delay time.Duration, answer func() string) readStreamerFunc {
	return func(string, WarpRoute, any) ([]byte, error) {
		time.Sleep(delay)
		return []byte(answer()), nil
	}
}

func TestReader(t *testing.T) {
	t.Run("a late answer serves the next read", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			reader := NewReader(slowPeer(3*time.Second, func() string { return "late" }), "route")

			_, err := reader.Read("node", []byte("q"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(3 * time.Second)

			answer, err := reader.Read("node", []byte("q"))
			require.NoError(t, err)
			assert.Equal(t, "late", string(answer))

			_, err = reader.Read("node", []byte("another question"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(3 * time.Second)
		})
	})

	t.Run("a prompt answer is never the previous one", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			count := 0
			reader := NewReader(slowPeer(readWait/2, func() string { count++; return strconv.Itoa(count) }), "route")

			for _, want := range []string{"1", "2"} {
				answer, err := reader.Read("node", []byte("q"))
				require.NoError(t, err)
				assert.Equal(t, want, string(answer))
			}
		})
	})

	t.Run("a failed request drops the previous answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			delay, failure := time.Duration(0), error(nil)
			reader := NewReader(readStreamerFunc(func(string, WarpRoute, any) ([]byte, error) {
				time.Sleep(delay)
				return []byte("answer"), failure
			}), "route")

			_, err := reader.Read("node", []byte("q"))
			require.NoError(t, err)

			delay, failure = 10*time.Second, warpnet.ErrNodeIsOffline
			answer, err := reader.Read("node", []byte("q"))
			require.NoError(t, err)
			assert.Equal(t, "answer", string(answer))
			time.Sleep(delay)

			_, err = reader.Read("node", []byte("q"))
			require.ErrorIs(t, err, warpnet.ErrNodeIsOffline)
			time.Sleep(delay)
		})
	})
}
