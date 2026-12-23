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
	"crypto/sha256"
	_ "embed"
	"errors"
	"slices"
	"strings"
)

// A recovery phrase is the store's 32-byte master key written as 24 BIP39
// words: 256 key bits and an 8-bit checksum.
const (
	mnemonicWordCount = 24
	mnemonicKeySize   = 32
	mnemonicWordBits  = 11
)

var ErrInvalidMnemonic = errors.New("invalid recovery phrase")

//go:embed bip39-english.txt
var mnemonicWordlist string

var mnemonicWords = strings.Fields(mnemonicWordlist)

func EncodeMnemonic(key []byte) (string, error) {
	if len(key) != mnemonicKeySize {
		return "", ErrInvalidMnemonic
	}
	bits := make([]byte, mnemonicKeySize+1)
	defer Wipe(bits)
	copy(bits, key)
	checksum := sha256.Sum256(key)
	bits[mnemonicKeySize] = checksum[0]

	words := make([]string, mnemonicWordCount)
	for i := range words {
		index := 0
		for bit := i * mnemonicWordBits; bit < (i+1)*mnemonicWordBits; bit++ {
			index = index<<1 | int(bits[bit/8]>>(7-bit%8)&1)
		}
		words[i] = mnemonicWords[index]
	}
	return strings.Join(words, " "), nil
}

func DecodeMnemonic(phrase string) ([]byte, error) {
	words := strings.Fields(strings.ToLower(phrase))
	if len(words) != mnemonicWordCount {
		return nil, ErrInvalidMnemonic
	}
	bits := make([]byte, mnemonicKeySize+1)
	defer Wipe(bits)
	for i, word := range words {
		index, isFound := slices.BinarySearch(mnemonicWords, word)
		if !isFound {
			return nil, ErrInvalidMnemonic
		}
		for bit := range mnemonicWordBits {
			if index>>(mnemonicWordBits-1-bit)&1 == 1 {
				pos := i*mnemonicWordBits + bit
				bits[pos/8] |= 1 << (7 - pos%8)
			}
		}
	}
	key := bits[:mnemonicKeySize]
	if checksum := sha256.Sum256(key); bits[mnemonicKeySize] != checksum[0] {
		return nil, ErrInvalidMnemonic
	}
	return slices.Clone(key), nil
}
