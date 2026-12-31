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

package audio

import (
	"cmp"
	"encoding/hex"
	"time"

	"github.com/Warp-net/warpnet/security"
)

// Track is an mp3 file with what its name and tags tell about it.
type Track struct {
	key      string
	data     []byte
	duration time.Duration
	speaker  string
	title    string
}

func NewTrack(name string, data []byte) (*Track, error) {
	leading, body := cutID3v2(data)
	stream := mp3Stream(body)
	info, err := stream.measure()
	if err != nil {
		return nil, err
	}
	trailing := readID3v1(body[info.end:])
	speaker, title := splitFileName(name)
	data = body[info.start:info.end:info.end]
	return &Track{
		key:      HashData(data),
		data:     data,
		duration: info.duration,
		speaker:  cmp.Or(speaker, leading.artist, trailing.artist),
		title:    cmp.Or(title, leading.title, trailing.title),
	}, nil
}

func (t *Track) Key() string {
	return t.key
}

func (t *Track) Data() []byte {
	return t.data
}

func (t *Track) Size() int64 {
	return int64(len(t.data))
}

func (t *Track) Duration() time.Duration {
	return t.duration
}

func (t *Track) Speaker() string {
	return t.speaker
}

func (t *Track) Title() string {
	return t.title
}

// HashData gives the key of an audio. The tags must be cut off first, then the same recording has the same key.
func HashData(data []byte) string {
	hash := security.ConvertToSHA256(data)
	return hex.EncodeToString(hash)
}
