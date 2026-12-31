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
	"encoding/binary"
)

const (
	id3v2HeaderSize = 10
	id3v1Size       = 128

	unsyncFlag   = 0x80
	extendedFlag = 0x40
	footerFlag   = 0x10
)

type tags struct {
	artist string
	title  string
}

type id3v2 struct {
	major byte
	flags byte
	body  []byte
}

func (t id3v2) unpackFrames() []byte {
	body := t.body
	if t.flags&unsyncFlag != 0 && t.major < 4 {
		body = bytes.ReplaceAll(body, []byte{0xFF, 0x00}, []byte{0xFF})
	}
	if t.flags&extendedFlag == 0 || t.major < 3 || len(body) < 4 {
		return body
	}
	size := int(binary.BigEndian.Uint32(body)) + 4
	if t.major == 4 {
		size = decodeSyncsafe(body)
	}
	if size < 0 || size > len(body) {
		return nil
	}
	return body[size:]
}

func (t id3v2) readFrameSize(header []byte) int {
	switch t.major {
	case 2:
		return int(header[3])<<16 | int(header[4])<<8 | int(header[5])
	case 4:
		return decodeSyncsafe(header[4:8])
	default:
		return int(binary.BigEndian.Uint32(header[4:8]))
	}
}

func (t id3v2) readTags() tags {
	var out tags
	idSize, headerSize := 4, 10
	if t.major == 2 {
		idSize, headerSize = 3, 6
	}
	body := t.unpackFrames()
	for len(body) > headerSize && body[0] != 0 {
		id, size := string(body[:idSize]), t.readFrameSize(body)
		if size < 0 || headerSize+size > len(body) {
			break
		}
		if size > 0 {
			value := body[headerSize : headerSize+size]
			switch id {
			case "TPE1", "TP1":
				out.artist = tagText{encoding: value[0], text: value[1:]}.clean()
			case "TIT2", "TT2":
				out.title = tagText{encoding: value[0], text: value[1:]}.clean()
			}
		}
		body = body[headerSize+size:]
	}
	return out
}

func cutID3v2(data []byte) (tags, []byte) {
	var out tags
	for len(data) >= id3v2HeaderSize && string(data[:3]) == "ID3" {
		end := id3v2HeaderSize + decodeSyncsafe(data[6:10])
		if end > len(data) {
			return out, data[id3v2HeaderSize:]
		}
		tag := id3v2{major: data[3], flags: data[5], body: data[id3v2HeaderSize:end]}
		if out == (tags{}) {
			out = tag.readTags()
		}
		if tag.flags&footerFlag != 0 {
			end = min(end+id3v2HeaderSize, len(data))
		}
		data = data[end:]
	}
	return out, data
}

func readID3v1(data []byte) tags {
	if len(data) < id3v1Size {
		return tags{}
	}
	tag := data[len(data)-id3v1Size:]
	if string(tag[:3]) != "TAG" {
		return tags{}
	}
	return tags{title: readID3v1Field(tag[3:33]), artist: readID3v1Field(tag[33:63])}
}

func readID3v1Field(field []byte) string {
	text, _, _ := bytes.Cut(field, []byte{0})
	return tagText{encoding: encodingLatin1, text: text}.clean()
}

func decodeSyncsafe(b []byte) int {
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}
