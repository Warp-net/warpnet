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

package voice

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kljensen/snowball/russian"
	"golang.org/x/text/unicode/norm"
)

const (
	tagsVersion = 1

	maxNameTags       = 64
	maxQueryTags      = 10
	maxSpellingLength = 64
	minTokenLetters   = 3
	minQueryLetters   = 3

	rootMark = "~"
)

var cyrillic = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ж': "zh", 'з': "z", 'и': "i", 'й': "i", 'к': "k",
	'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f",
	'х': "h", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "sh", 'ъ': "", 'ы': "i", 'ь': "", 'э': "e", 'ю': "iu",
	'я': "ia", 'і': "i", 'ї': "i", 'є': "e", 'ґ': "g", 'ў': "u", 'ђ': "dj", 'ј': "i", 'љ': "l", 'њ': "n", 'ћ': "ch", 'џ': "dzh",
}

var commonSpelling = strings.NewReplacer("shch", "sh", "sch", "sh", "kh", "h", "ph", "f", "x", "ks", "y", "i", "j", "i", "w", "v")

// audioTag is a word of the speaker or the title, spelled the same way whatever its
// letters and ending are: "маяки" finds "Маяк" and "Kino" finds "Кино".
type audioTag struct {
	spelling string // the whole word in Latin letters
	root     string // the word without its ending, only for Cyrillic
}

func (t audioTag) listForms() []string {
	if t.root == "" {
		return []string{t.spelling}
	}
	return []string{t.spelling, t.root}
}

func (t audioTag) matches(asked audioTag) bool {
	return t.spelling == asked.spelling || (asked.root != "" && t.root == asked.root)
}

func newAudioTags(names ...string) (tags []audioTag) {
	text := strings.Join(names, " ")
	text = norm.NFKC.String(text)
	text = strings.ToLower(text)
	text = removeMarks(text)
	for _, token := range strings.FieldsFunc(text, isSeparator) {
		if utf8.RuneCountInString(token) < minTokenLetters && !strings.ContainsFunc(token, unicode.IsDigit) {
			continue
		}
		tag := audioTag{spelling: spellInLatin(token)}
		if strings.ContainsFunc(token, isCyrillic) {
			root := russian.Stem(token, true)
			tag.root = rootMark + spellInLatin(root)
		}
		if tag.spelling != "" && len(tags) < maxNameTags && !slices.Contains(tags, tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}

func listAllForms(tags []audioTag) (forms []string) {
	for _, tag := range tags {
		forms = append(forms, tag.listForms()...)
	}
	return forms
}

func isSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func removeMarks(text string) string {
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

func spellInLatin(token string) string {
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
	for _, r := range commonSpelling.Replace(latin.String()) {
		if r == previous && unicode.IsLetter(r) {
			continue
		}
		if out.Len() >= maxSpellingLength {
			break
		}
		out.WriteRune(r)
		previous = r
	}
	return out.String()
}

func newQueryTags(query string) []audioTag {
	tags := newAudioTags(query)
	return tags[:min(len(tags), maxQueryTags)]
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

// isMatching tells whether every asked audioTag is there. The last one may be still being typed.
func isMatching(query, tags []audioTag, isLastUnfinished bool) bool {
	for i, asked := range query {
		isUnfinished := isLastUnfinished && i == len(query)-1
		isFound := slices.ContainsFunc(tags, func(tag audioTag) bool {
			return tag.matches(asked) || (isUnfinished && strings.HasPrefix(tag.spelling, asked.spelling))
		})
		if !isFound {
			return false
		}
	}
	return len(query) > 0
}
