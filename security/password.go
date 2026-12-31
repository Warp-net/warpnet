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

package security

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	root "github.com/Warp-net/warpnet"
)

// minPasswordBits: 2^35 guesses at the price of DeriveDatabaseKey take one laptop
// about 900 years.
const minPasswordBits = 35

const (
	loginBits    = 1
	wordBits     = 11
	sequenceBits = 5
	yearBits     = 6
	letterBits   = 5
	digitBits    = 3.3
	symbolBits   = 5

	minWordLength     = 3
	minSequenceLength = 4
	yearLength        = 4
)

var keyboardSequences = []string{
	"0123456789", "1234567890", "abcdefghijklmnopqrstuvwxyz",
	"qwertyuiop", "asdfghjkl", "zxcvbnm", "qazwsxedc", "1qaz2wsx3edc", "!@#$%^&*()",
}

// commonPasswords are words leaked passwords are built on; the last ones are
// Russian, transliterated or typed on the English layout.
var commonPasswords = strings.Fields(`
admin adobe amanda andrew angel anthony apple ashley austin baby bailey banana baseball basketball batman
biteme blink buster charlie cheese chelsea chocolate computer cookie corvette dakota dallas daniel david
default donald dragon eagles facebook ferrari flower football freedom george ginger google guest hannah harley
heather hello hockey hunter iloveyou internet jackson jasmine jennifer jessica jordan joseph joshua justin
killer lakers letmein linkedin london loveme lovely maggie marina martin master matrix matthew melissa mercedes
merlin michael michelle mickey minecraft monkey monster mustang nicole nothing pass passwd password patrick pepper
phoenix pokemon porsche princess purple qwerty rabbit ranger robert samantha samsung scooter secret server shadow
silver slayer snoopy soccer sophie spider starwars steelers summer sunshine superman taylor tennis test thomas
thunder tigger trustno twitter user warpnet welcome whatever william winner winter wizard yankees yellow zombie
aleksandr anastasia andrey elena ivan kotik krasota lubov lyubov maksim masha natasha nikita olga parol pavel
privet rossiya sergey solnce solnyshko svetlana tatiana vadim vladimir zaika gfhjkm ghbdtn yfnfif cfif`)

var (
	guessableWords = slices.Concat(strings.Fields(root.GetMnemonicWordlist()), commonPasswords)
	yearPattern    = regexp.MustCompile(`^(19|20)\d\d`)
	lookalikes     = strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "@", "a", "$", "s", "!", "i")
)

// IsPasswordEasyToGuess reports whether a password is mostly made of what attackers try
// first: the login, common words, years and keyboard rows.
func IsPasswordEasyToGuess(login, password string) bool {
	login = strings.ToLower(login)
	lowerPassword := strings.ToLower(password)
	bits := 0.0
	if lowerPassword != password {
		bits++
	}
	for rest := lowerPassword; rest != ""; {
		withoutLookalikes := lookalikes.Replace(rest)

		// one more character
		r := []rune(rest)[0]
		length, partBits := len(string(r)), float64(symbolBits)
		switch {
		case unicode.IsDigit(r):
			partBits = digitBits
		case unicode.IsLetter(r):
			partBits = letterBits
		}

		// or a longer part attackers have in a list
		if yearPattern.MatchString(rest) {
			length, partBits = yearLength, yearBits
		}
		for _, word := range guessableWords {
			isWord := strings.HasPrefix(rest, word) || strings.HasPrefix(withoutLookalikes, word)
			if isWord && len(word) >= minWordLength && len(word) > length {
				length, partBits = len(word), wordBits
			}
		}
		if sequence := countSequenceLength(rest); sequence >= minSequenceLength && sequence >= length {
			length, partBits = sequence, sequenceBits
		}
		isLogin := strings.HasPrefix(rest, login) || strings.HasPrefix(withoutLookalikes, login)
		if isLogin && len(login) >= minWordLength {
			length, partBits = len(login), loginBits
		}

		bits += partBits
		rest = rest[min(length, len(rest)):]
	}
	return bits < minPasswordBits
}

// countSequenceLength returns how many first characters of s repeat one character or
// walk along a keyboard sequence, either way.
func countSequenceLength(s string) int {
	longest := len(s) - len(strings.TrimLeft(s, s[:1]))
	for _, sequence := range keyboardSequences {
		backward := []byte(sequence)
		slices.Reverse(backward)
		for _, row := range []string{sequence, string(backward)} {
			_, following, isFound := strings.Cut(row, s[:1])
			length := 0
			for isFound && length < min(len(s)-1, len(following)) && s[length+1] == following[length] {
				length++
			}
			longest = max(longest, length+1)
		}
	}
	return longest
}
