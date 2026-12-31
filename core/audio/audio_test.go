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
	"errors"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

func buildSilentFrame(fill byte) []byte {
	f := bytes.Repeat([]byte{fill}, 417)
	copy(f, []byte{0xFF, 0xFB, 0x90, 0x00})
	return f
}

func buildSound(frames int) []byte {
	out := make([]byte, 0, frames*417)
	for i := range frames {
		out = append(out, buildSilentFrame(byte(i%200))...)
	}
	return out
}

func encodeCP1251(t *testing.T, s string) []byte {
	t.Helper()
	b, err := charmap.Windows1251.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func encodeUTF16LE(s string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func buildID3v23(frames map[string][]byte) []byte {
	var body []byte
	for id, value := range frames {
		body = append(body, id...)
		body = binary.BigEndian.AppendUint32(body, uint32(len(value)))
		body = append(body, 0, 0)
		body = append(body, value...)
	}
	body = append(body, make([]byte, 64)...)
	n := len(body)
	return slices.Concat([]byte{
		'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F),
	}, body)
}

func buildID3v1(title, artist []byte) []byte {
	tag := make([]byte, 128)
	copy(tag, "TAG")
	copy(tag[3:33], title)
	copy(tag[33:63], artist)
	return tag
}

func TestTrack_TagsDoNotChangeTheSound(t *testing.T) {
	raw := buildSound(200)
	plain, err := NewTrack("", raw)
	if err != nil {
		t.Fatal(err)
	}
	tagged := append(buildID3v23(map[string][]byte{"TIT2": append([]byte{1}, encodeUTF16LE("Маяк")...)}), raw...)
	tagged = append(tagged, []byte("APETAGEX some binary garbage")...)
	tagged = append(tagged, buildID3v1([]byte("x"), []byte("y"))...)
	got, err := NewTrack("", tagged)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Data(), plain.Data()) || !bytes.Equal(got.Data(), raw) {
		t.Fatalf("sound differs: %d vs %d vs %d", len(got.Data()), len(plain.Data()), len(raw))
	}
	if plain.Key() != got.Key() {
		t.Fatal("the same sound must have the same key")
	}
	if got.Title() != "Маяк" || got.Speaker() != "y" {
		t.Fatalf("tags: %q %q", got.Title(), got.Speaker())
	}
	want := 200 * 1152 * time.Second / 44100
	if d := got.Duration() - want; d > time.Millisecond || d < -time.Millisecond {
		t.Fatalf("duration %s, want %s", got.Duration(), want)
	}
}

func TestTrack_InfoFrameIsNotCounted(t *testing.T) {
	info := buildSilentFrame(0)
	copy(info[36:], "Xing")
	track, err := NewTrack("", append(info, buildSound(100)...))
	if err != nil {
		t.Fatal(err)
	}
	want := 100 * 1152 * time.Second / 44100
	if d := track.Duration() - want; d > time.Millisecond || d < -time.Millisecond {
		t.Fatalf("duration %s, want %s", track.Duration(), want)
	}
}

func TestTrack_ResyncsAfterDamage(t *testing.T) {
	data := append(buildSound(50), bytes.Repeat([]byte{0x11}, 500_000)...)
	data = append(data, buildSound(50)...)
	track, err := NewTrack("", data)
	if err != nil {
		t.Fatal(err)
	}
	want := 100 * 1152 * time.Second / 44100
	if d := track.Duration() - want; d > time.Millisecond || d < -time.Millisecond {
		t.Fatalf("duration %s, want %s", track.Duration(), want)
	}
}

func TestTrack_Refuses(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":       nil,
		"text":        bytes.Repeat([]byte("hello "), 10_000),
		"wav":         append([]byte("RIFF\x00\x00\x00\x00WAVEfmt "), make([]byte, 100_000)...),
		"few frames":  buildSound(3),
		"all ones":    bytes.Repeat([]byte{0xFF}, 100_000),
		"broken id3":  []byte("ID3\x03\x00\x00\x7f\x7f\x7f\x7f"),
		"only id3":    buildID3v23(map[string][]byte{"TIT2": {0, 'a'}}),
		"cut header":  {0xFF, 0xFB},
		"id3 no body": []byte("ID3"),
	} {
		if _, err := NewTrack("", data); !errors.Is(err, ErrNotMP3) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTagText(t *testing.T) {
	mojibake, _ := charmap.Windows1252.NewDecoder().Bytes(encodeCP1251(t, "Ария"))
	double, _ := charmap.ISO8859_1.NewDecoder().Bytes([]byte("Маэстро"))
	latin, _ := charmap.Windows1252.NewEncoder().Bytes([]byte("Motörhead"))
	for _, tc := range []struct {
		name     string
		encoding byte
		in       []byte
		want     string
	}{
		{"cp1251 marked as latin1", encodingLatin1, encodeCP1251(t, "Кино (live) ёж"), "Кино (live) ёж"},
		{"latin1", encodingLatin1, latin, "Motörhead"},
		{"utf8 marked as latin1", encodingLatin1, []byte("Земфира"), "Земфира"},
		{"utf16", encodingUTF16, encodeUTF16LE("Аквариум"), "Аквариум"},
		{"cp1251 saved as utf16", encodingUTF16, encodeUTF16LE(string(mojibake)), "Ария"},
		{"cp1251 saved as utf8", encodingUTF8, mojibake, "Ария"},
		{"utf8 encoded twice", encodingUTF16, encodeUTF16LE(string(double)), "Маэстро"},
		{"french in utf16", encodingUTF16, encodeUTF16LE("Café del Mar"), "Café del Mar"},
		{"ascii", encodingLatin1, []byte("Night Tram"), "Night Tram"},
	} {
		if got := (tagText{encoding: tc.encoding, text: tc.in}).decode(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSplitFileName(t *testing.T) {
	for in, want := range map[string][2]string{
		"Северный ветер - Маяк.mp3": {"Северный ветер", "Маяк"},
		"Старый_порт_—_Чайки.MP3":   {"Старый порт", "Чайки"},
		"track01.mp3":            {"", "track01"},
		".mp3":                   {"", ""},
		"A - B - C.mp3":          {"A", "B - C"},
		"A – B - C.mp3":          {"A", "B - C"},
		"Анна - Как доехать.mp3": {"Анна", "Как доехать"},
		"Санкт-Петербург.mp3":    {"", "Санкт-Петербург"},
		"поздравление с новым годом.mp3": {"", "поздравление с новым годом"},
		"Мр. Смит - Речь":                {"Мр. Смит", "Речь"},
		"Андреи\u0306 - Чаи\u0306.mp3":   {"Андрей", "Чай"},
	} {
		if artist, title := splitFileName(in); artist != want[0] || title != want[1] {
			t.Errorf("%s: %q %q", in, artist, title)
		}
	}
}

func FuzzTrack(f *testing.F) {
	f.Add(buildSound(20))
	f.Add(append(buildID3v23(map[string][]byte{"TPE1": {1, 0xFF, 0xFE, 65, 0}, "USLT": {1, 'e', 'n', 'g', 0, 0}}), buildSound(20)...))
	f.Fuzz(func(t *testing.T, data []byte) {
		track, err := NewTrack("", data)
		if err == nil && (len(track.Data()) == 0 || track.Duration() <= 0) {
			t.Fatal("accepted an empty track")
		}
	})
}
