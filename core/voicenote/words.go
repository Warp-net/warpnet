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

package voicenote

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/domain"
	"github.com/kljensen/snowball/russian"
	"golang.org/x/text/unicode/norm"
)

const (
	wordsVersion = 1

	maxNameWords    = 64
	maxQueryWords   = 10
	maxWordLength   = 64
	minWordLetters  = 3
	minQueryLetters = 3

	stemMark = "~"
)

var cyrillic = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ж': "zh", 'з': "z", 'и': "i", 'й': "i", 'к': "k",
	'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f",
	'х': "h", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "sh", 'ъ': "", 'ы': "i", 'ь': "", 'э': "e", 'ю': "iu",
	'я': "ia", 'і': "i", 'ї': "i", 'є': "e", 'ґ': "g", 'ў': "u", 'ђ': "dj", 'ј': "i", 'љ': "l", 'њ': "n", 'ћ': "ch", 'џ': "dzh",
}

var latinSpelling = strings.NewReplacer("shch", "sh", "sch", "sh", "kh", "h", "ph", "f", "x", "ks", "y", "i", "j", "i", "w", "v")

type word struct {
	full string
	stem string
}

func (w word) keys() []string {
	if w.stem == "" {
		return []string{w.full}
	}
	return []string{w.full, w.stem}
}

func (w word) matches(asked word) bool {
	return w.full == asked.full || (asked.stem != "" && w.stem == asked.stem)
}

func wordsOf(names ...string) (words []word) {
	isSeparator := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	text := strings.ToLower(norm.NFKC.String(strings.Join(names, " ")))
	for _, token := range strings.FieldsFunc(withoutMarks(text), isSeparator) {
		if utf8.RuneCountInString(token) < minWordLetters && !strings.ContainsFunc(token, unicode.IsDigit) {
			continue
		}
		w := word{full: folded(token)}
		if strings.ContainsFunc(token, isCyrillic) {
			w.stem = stemMark + folded(russian.Stem(token, true))
		}
		if w.full != "" && len(words) < maxNameWords && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	return words
}

func withoutMarks(text string) string {
	var out strings.Builder
	for _, r := range text {
		switch {
		case r == 'ё':
			out.WriteRune('е')
		case unicode.Is(unicode.Mn, r), strings.ContainsRune("'’`ʼ", r):
		case isCyrillic(r):
			out.WriteRune(r)
		default:
			for _, part := range norm.NFKD.String(string(r)) {
				if !unicode.Is(unicode.Mn, part) {
					out.WriteRune(part)
				}
			}
		}
	}
	return out.String()
}

func isCyrillic(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }

func folded(token string) string {
	var latin strings.Builder
	for _, r := range token {
		if letters, ok := cyrillic[r]; ok {
			latin.WriteString(letters)
		} else {
			latin.WriteRune(r)
		}
	}
	var (
		out      strings.Builder
		previous rune
	)
	for _, r := range latinSpelling.Replace(latin.String()) {
		if r == previous && unicode.IsLetter(r) {
			continue
		}
		if out.Len() >= maxWordLength {
			break
		}
		out.WriteRune(r)
		previous = r
	}
	return out.String()
}

func queryWords(query string) []word {
	words := wordsOf(query)
	return words[:min(len(words), maxQueryWords)]
}

func isLongEnough(query string) bool {
	letters := 0
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			letters++
		}
	}
	return letters >= minQueryLetters
}

func isMatching(query, words []word, isLastPartial bool) bool {
	for i, asked := range query {
		isPartial := isLastPartial && i == len(query)-1
		isFound := slices.ContainsFunc(words, func(w word) bool {
			return w.matches(asked) || (isPartial && strings.HasPrefix(w.full, asked.full))
		})
		if !isFound {
			return false
		}
	}
	return len(query) > 0
}

func wordsOfVoice(voice domain.Voice) []word {
	return wordsOf(voice.Speaker, voice.Title)
}
