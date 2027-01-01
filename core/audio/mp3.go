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
	"bytes"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/docker/go-units"
)

const ErrNotMP3 warpnet.WarpError = "audio: not an mp3 file"

const MaxSize = 36 * units.MiB

const (
	frameHeaderSize = 4
	minFrames       = 8
	maxResync       = 1 << 20
	syncChain       = 3
)

const (
	mpeg25 = 0
	mpeg2  = 2
	mpeg1  = 3

	layer3 = 1

	monoMode = 3

	vbriOffset = 36
)

var bitratesV1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}

var bitratesV2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}

var sampleRates = map[byte][3]int{
	mpeg1:  {44100, 48000, 32000},
	mpeg2:  {22050, 24000, 16000},
	mpeg25: {11025, 12000, 8000},
}

type frame struct {
	size       int
	samples    int
	sampleRate int
	infoOffset int
}

func (f frame) duration() time.Duration {
	return time.Duration(f.samples) * time.Second / time.Duration(f.sampleRate)
}

func (f frame) isInfo(b []byte) bool {
	mark := f.readMark(b, f.infoOffset)
	return mark == "Xing" || mark == "Info" || f.readMark(b, vbriOffset) == "VBRI"
}

func (frame) readMark(b []byte, offset int) string {
	if len(b) < offset+4 {
		return ""
	}
	return string(b[offset : offset+4])
}

type mp3Stream []byte

func (s mp3Stream) measure() (mp3Info, error) {
	start, ok := s.findSync(0)
	if !ok {
		return mp3Info{}, ErrNotMP3
	}
	info := mp3Info{start: start, end: start}
	pos, frames := start, 0
	for pos+frameHeaderSize <= len(s) {
		f, ok := s.readFrame(pos)
		if !ok {
			next, found := s.findSync(pos)
			if !found {
				break
			}
			pos = next
			continue
		}
		if pos+f.size > len(s) {
			break
		}
		if frames != 0 || !f.isInfo(s[pos:pos+f.size]) {
			info.duration += f.duration()
		}
		frames++
		pos += f.size
		info.end = pos
	}
	if frames < minFrames {
		return mp3Info{}, ErrNotMP3
	}
	return info, nil
}

func (s mp3Stream) findSync(from int) (int, bool) {
	limit := min(len(s)-frameHeaderSize, from+maxResync)
	for i := from; i <= limit; i++ {
		next := bytes.IndexByte(s[i:limit+1], 0xFF)
		if next < 0 {
			return 0, false
		}
		i += next
		if s.isSynced(i) {
			return i, true
		}
	}
	return 0, false
}

func (s mp3Stream) isSynced(pos int) bool {
	for range syncChain {
		if pos == len(s) {
			return true
		}
		if pos > len(s) {
			return false
		}
		f, ok := s.readFrame(pos)
		if !ok {
			return false
		}
		pos += f.size
	}
	return true
}

func (s mp3Stream) readFrame(pos int) (frame, bool) {
	b := s[pos:]
	if len(b) < frameHeaderSize || b[0] != 0xFF || b[1]&0xE0 != 0xE0 {
		return frame{}, false
	}
	version := b[1] >> 3 & 3
	rates, ok := sampleRates[version]
	if !ok || b[1]>>1&3 != layer3 {
		return frame{}, false
	}
	rateIndex := b[2] >> 2 & 3
	if int(rateIndex) >= len(rates) {
		return frame{}, false
	}

	bitrates, samples, sideInfo, monoSideInfo := bitratesV2, 576, 17, 9
	if version == mpeg1 {
		bitrates, samples, sideInfo, monoSideInfo = bitratesV1, 1152, 32, 17
	}
	if b[3]>>6 == monoMode {
		sideInfo = monoSideInfo
	}
	bitrate := bitrates[b[2]>>4]
	if bitrate == 0 {
		return frame{}, false
	}

	rate := rates[rateIndex]
	return frame{
		size:       samples/8*bitrate*1000/rate + int(b[2]>>1&1),
		samples:    samples,
		sampleRate: rate,
		infoOffset: frameHeaderSize + sideInfo,
	}, true
}

type mp3Info struct {
	start    int
	end      int
	duration time.Duration
}
