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
	maxNameLength = 200

	mp3Ext = ".mp3"
	dashes = "-–—"
)

const (
	encodingLatin1 = iota
	encodingUTF16
	encodingUTF16BE
	encodingUTF8
)

type tagText struct {
	encoding byte
	text     []byte
}

func (t tagText) clean() string {
	decoded := t.decode()
	text, _, _ := strings.Cut(decoded, "\x00")
	return CleanName(text)
}

func (t tagText) decode() string {
	switch t.encoding {
	case encodingUTF16, encodingUTF16BE:
		text := t.decodeUTF16()
		return repairCyrillic(text)
	case encodingUTF8:
		text := strings.ToValidUTF8(string(t.text), "")
		return repairCyrillic(text)
	default:
		return decodeLegacy(t.text)
	}
}

func (t tagText) decodeUTF16() string {
	b := t.text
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

// CleanName tidies up the name of a voice, its speaker or its album.
func CleanName(name string) string {
	name = strings.Map(dropControl, name)
	name = strings.ToValidUTF8(name, "")
	name = norm.NFC.String(name)
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) <= maxNameLength {
		return name
	}
	return strings.TrimSpace(string([]rune(name)[:maxNameLength]))
}

// repairCyrillic returns the text that was saved in a wrong encoding.
func repairCyrillic(s string) string {
	b, ok := encodeLegacy(s)
	if !ok || (!utf8.Valid(b) && !isWindows1251(b)) {
		return s
	}
	return decodeLegacy(b)
}

func encodeLegacy(s string) ([]byte, bool) {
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

func decodeLegacy(text []byte) string {
	if utf8.Valid(text) {
		return string(text)
	}
	table := charmap.Windows1252
	if isWindows1251(text) {
		table = charmap.Windows1251
	}
	out, err := table.NewDecoder().Bytes(text)
	if err != nil {
		return strings.ToValidUTF8(string(text), "")
	}
	return string(out)
}

func isWindows1251(text []byte) bool {
	var cyrillic, latin int
	for word := range bytes.FieldsSeq(text) {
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

func dropControl(r rune) rune {
	if r == '\t' || r == '\n' || r == '\r' {
		return ' '
	}
	if r < ' ' || r == 0x7F {
		return -1
	}
	return r
}

func splitFileName(name string) (speaker, title string) {
	if ext := len(name) - len(mp3Ext); ext >= 0 && strings.EqualFold(name[ext:], mp3Ext) {
		name = name[:ext]
	}
	name = strings.ReplaceAll(name, "_", " ")
	name = CleanName(name)
	runes := []rune(name)
	for i := 1; i+1 < len(runes); i++ {
		if strings.ContainsRune(dashes, runes[i]) && runes[i-1] == ' ' && runes[i+1] == ' ' {
			speaker = CleanName(string(runes[:i]))
			title = CleanName(string(runes[i+1:]))
			return speaker, title
		}
	}
	return "", name
}
