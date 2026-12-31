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
)

// minPasswordBits is how hard a password must be to guess. At the price of
// DeriveDatabaseKey 2^35 guesses take one laptop about 900 years.
const minPasswordBits = 35

// How many bits a part of a password adds: the size of the list an attacker
// takes it from.
const (
	wordBits      = 11 // one of a few thousand words
	sequenceBits  = 5  // 1234, qwerty, aaaa
	yearBits      = 6
	letterBits    = 5
	digitBits     = 3.3
	symbolBits    = 5
	loginBits     = 1
	minWordLength = 3
	minSequence   = 4
)

// sequences are the rows and alphabets people walk along, both ways.
var sequences = []string{
	"0123456789", "1234567890", "abcdefghijklmnopqrstuvwxyz",
	"qwertyuiop", "asdfghjkl", "zxcvbnm", "qazwsxedc", "1qaz2wsx3edc", "!@#$%^&*()",
}

// commonPasswords are the words leaked passwords are built on, besides the
// words of the recovery phrases; the last ones are Russian words, transliterated or
// typed on the English layout.
var commonPasswords = strings.Fields(`
admin adobe amanda andrew angel anthony apple ashley austin baby bailey banana baseball basketball batman
biteme blink buster charlie cheese chelsea chocolate claude computer cookie corvette dakota dallas daniel david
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
	guessableWords = slices.Concat(mnemonicWords, commonPasswords)
	yearPattern    = regexp.MustCompile(`^(19|20)\d\d`)
	lookalikes     = strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "@", "a", "$", "s", "!", "i")
)

// IsEasyToGuess reports whether a password can be guessed the way attackers do:
// from common words, the login, years and keyboard rows with a few characters around.
func IsEasyToGuess(login, password string) bool {
	lower := strings.ToLower(password)
	readable := lookalikes.Replace(lower) // one byte for one byte, so places stay
	bits := 0.0
	if lower != password {
		bits++ // capitals mostly stand where they are expected
	}
	for i := 0; i < len(lower); {
		length, partBits := findGuessablePart(strings.ToLower(login), lower[i:], readable[i:])
		bits += partBits
		i += length
	}
	return bits < minPasswordBits
}

// findGuessablePart returns the longest part an attacker has in a list at the
// start of lower, or its first character, and the bits it adds.
func findGuessablePart(login, lower, readable string) (length int, bits float64) {
	if len(login) >= minWordLength && (strings.HasPrefix(lower, login) || strings.HasPrefix(readable, login)) {
		return len(login), loginBits
	}
	for _, word := range guessableWords {
		isLonger := len(word) >= minWordLength && len(word) > length
		if isLonger && (strings.HasPrefix(lower, word) || strings.HasPrefix(readable, word)) {
			length, bits = len(word), wordBits
		}
	}
	if sequence := countSequence(lower); sequence >= minSequence && sequence >= length {
		length, bits = sequence, sequenceBits
	}
	if length < len("2026") && yearPattern.MatchString(lower) {
		length, bits = len("2026"), yearBits
	}
	if length > 0 {
		return length, bits
	}
	r := []rune(lower)[0]
	switch {
	case unicode.IsDigit(r):
		bits = digitBits
	case unicode.IsLetter(r):
		bits = letterBits
	default:
		bits = symbolBits
	}
	return len(string(r)), bits
}

// countSequence returns how many characters at the start of s repeat one
// character or walk along one of the sequences.
func countSequence(s string) int {
	longest := len(s) - len(strings.TrimLeft(s, s[:1]))
	for _, sequence := range sequences {
		backward := []byte(sequence)
		slices.Reverse(backward)
		for _, row := range []string{sequence, string(backward)} {
			start := strings.IndexByte(row, s[0])
			if start < 0 {
				continue
			}
			row = row[start:]
			length := 0
			for length < min(len(s), len(row)) && s[length] == row[length] {
				length++
			}
			longest = max(longest, length)
		}
	}
	return longest
}
