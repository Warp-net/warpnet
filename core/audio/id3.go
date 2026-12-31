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
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

const (
	id3v2HeaderSize = 10
	id3v1Size       = 128

	unsyncFlag   = 0x80
	extendedFlag = 0x40
	footerFlag   = 0x10

	maxTagLength = 200

	mp3Ext = ".mp3"
	dashes = "-–—"
)

const (
	encodingLatin1 = iota
	encodingUTF16
	encodingUTF16BE
	encodingUTF8
)

type tags struct {
	artist string
	title  string
}

func readID3v2(data []byte) (tags, []byte) {
	var out tags
	for len(data) >= id3v2HeaderSize && string(data[:3]) == "ID3" {
		major, flags := data[3], data[5]
		end := id3v2HeaderSize + syncsafe(data[6:10])
		if end > len(data) {
			return out, data[id3v2HeaderSize:]
		}
		body := data[id3v2HeaderSize:end]
		if flags&unsyncFlag != 0 && major < 4 {
			body = bytes.ReplaceAll(body, []byte{0xFF, 0x00}, []byte{0xFF})
		}
		if out == (tags{}) {
			out = readID3v2Frames(skipExtendedHeader(body, major, flags), major)
		}
		if flags&footerFlag != 0 {
			end = min(end+id3v2HeaderSize, len(data))
		}
		data = data[end:]
	}
	return out, data
}

func skipExtendedHeader(body []byte, major, flags byte) []byte {
	if flags&extendedFlag == 0 || major < 3 || len(body) < 4 {
		return body
	}
	size := int(binary.BigEndian.Uint32(body)) + 4
	if major == 4 {
		size = syncsafe(body)
	}
	if size < 0 || size > len(body) {
		return nil
	}
	return body[size:]
}

func readID3v2Frames(body []byte, major byte) tags {
	var out tags
	idSize, headerSize := 4, 10
	if major == 2 {
		idSize, headerSize = 3, 6
	}
	for len(body) > headerSize && body[0] != 0 {
		id := string(body[:idSize])
		var size int
		switch major {
		case 2:
			size = int(body[3])<<16 | int(body[4])<<8 | int(body[5])
		case 4:
			size = syncsafe(body[4:8])
		default:
			size = int(binary.BigEndian.Uint32(body[4:8]))
		}
		if size < 0 || headerSize+size > len(body) {
			break
		}
		if size == 0 {
			body = body[headerSize:]
			continue
		}
		value := body[headerSize : headerSize+size]
		switch id {
		case "TPE1", "TP1":
			out.artist = cleanTag(decodeText(value[0], value[1:]))
		case "TIT2", "TT2":
			out.title = cleanTag(decodeText(value[0], value[1:]))
		}
		body = body[headerSize+size:]
	}
	return out
}

func readID3v1(data []byte) tags {
	if len(data) < id3v1Size {
		return tags{}
	}
	tag := data[len(data)-id3v1Size:]
	if string(tag[:3]) != "TAG" {
		return tags{}
	}
	return tags{
		title:  cleanTag(decodeText(encodingLatin1, untilZero(tag[3:33]))),
		artist: cleanTag(decodeText(encodingLatin1, untilZero(tag[33:63]))),
	}
}

func untilZero(b []byte) []byte {
	b, _, _ = bytes.Cut(b, []byte{0})
	return b
}

func decodeText(encoding byte, b []byte) string {
	switch encoding {
	case encodingUTF16, encodingUTF16BE:
		return repairCyrillic(decodeUTF16(b))
	case encodingUTF8:
		return repairCyrillic(strings.ToValidUTF8(string(b), ""))
	default:
		return decodeLegacy(b)
	}
}

func decodeUTF16(b []byte) string {
	var order binary.ByteOrder = binary.BigEndian
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		order = binary.LittleEndian
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		units = append(units, order.Uint16(b[i:]))
	}
	return strings.TrimPrefix(string(utf16.Decode(units)), "\uFEFF")
}

func decodeLegacy(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	table := charmap.Windows1252
	if isCyrillic1251(b) {
		table = charmap.Windows1251
	}
	out, err := table.NewDecoder().Bytes(b)
	if err != nil {
		return strings.ToValidUTF8(string(b), "")
	}
	return string(out)
}

func repairCyrillic(s string) string {
	b, ok := legacyBytes(s)
	if !ok {
		return s
	}
	if utf8.Valid(b) {
		return string(b)
	}
	if !isCyrillic1251(b) {
		return s
	}
	out, err := charmap.Windows1251.NewDecoder().Bytes(b)
	if err != nil {
		return s
	}
	return string(out)
}

func legacyBytes(s string) ([]byte, bool) {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r <= 0xFF {
			out = append(out, byte(r)) //#nosec
			continue
		}
		b, ok := charmap.Windows1252.EncodeRune(r)
		if !ok {
			return nil, false
		}
		out = append(out, b)
	}
	return out, true
}

func isCyrillic1251(b []byte) bool {
	var cyrillic, latin int
	for word := range bytes.FieldsSeq(b) {
		var high, low int
		for _, c := range word {
			switch {
			case c >= 0xC0 || c == 0xA8 || c == 0xB8:
				high++
			case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
				low++
			}
		}
		if high > low {
			cyrillic += high
			continue
		}
		if high > 0 {
			latin += high
		}
	}
	return cyrillic > latin
}

func cleanTag(s string) string {
	s, _, _ = strings.Cut(s, "\x00")
	return CleanName(s)
}

func CleanName(s string) string {
	s = strings.Join(strings.Fields(norm.NFC.String(strings.ToValidUTF8(strings.Map(dropControl, s), ""))), " ")
	return truncate(s, maxTagLength)
}

func dropControl(r rune) rune {
	if r == '\t' || r == '\n' || r == '\r' {
		return ' '
	}
	if r < ' ' || r == 0x7F {
		return -1
	}
	return r
}

func truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:limit]))
}

func NameFromFile(name string) (artist, title string) {
	if ext := len(name) - len(mp3Ext); ext >= 0 && strings.EqualFold(name[ext:], mp3Ext) {
		name = name[:ext]
	}
	name = CleanName(strings.ReplaceAll(name, "_", " "))
	runes := []rune(name)
	for i := 1; i+1 < len(runes); i++ {
		if strings.ContainsRune(dashes, runes[i]) && runes[i-1] == ' ' && runes[i+1] == ' ' {
			return CleanName(string(runes[:i])), CleanName(string(runes[i+1:]))
		}
	}
	return "", name
}

func syncsafe(b []byte) int {
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}
