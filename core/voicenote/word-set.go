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
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"slices"
)

const (
	bitsPerWord    = 16
	hashesPerWord  = 11
	minWordSet     = 64
	maxWordSet     = 128 << 10
	maxWordSetFill = 0.6

	maxDigestWords = maxWordSet * 8 / bitsPerWord
)

type wordSet []byte

type wordHash struct {
	first, step uint64
}

func hashWord(word string) wordHash {
	sum := sha256.Sum256([]byte(word))
	return wordHash{first: binary.BigEndian.Uint64(sum[:8]), step: binary.BigEndian.Uint64(sum[8:16]) | 1}
}

type askedHashes [][]wordHash

func hashAsked(words []word) askedHashes {
	asked := make(askedHashes, 0, len(words))
	for _, w := range words {
		keys := w.keys()
		hashes := make([]wordHash, 0, len(keys))
		for _, key := range keys {
			hashes = append(hashes, hashWord(key))
		}
		asked = append(asked, hashes)
	}
	return asked
}

func newWordSet(words []string) wordSet {
	words = words[:min(len(words), maxDigestWords)]
	set := make(wordSet, max(minWordSet, (len(words)*bitsPerWord+7)/8))
	for _, word := range words {
		hash := hashWord(word)
		for i := range uint64(hashesPerWord) {
			index, mask := set.position(hash, i)
			set[index] |= mask
		}
	}
	return set
}

func (s wordSet) position(hash wordHash, i uint64) (index uint64, mask byte) {
	bit := (hash.first + i*hash.step) % (uint64(len(s)) * 8)
	return bit / 8, 1 << (bit % 8)
}

func (s wordSet) has(hash wordHash) bool {
	for i := range uint64(hashesPerWord) {
		if index, mask := s.position(hash, i); s[index]&mask == 0 {
			return false
		}
	}
	return true
}

func (s wordSet) hasAll(asked askedHashes) bool {
	for _, hashes := range asked {
		if !slices.ContainsFunc(hashes, s.has) {
			return false
		}
	}
	return true
}

func (s wordSet) isValid() bool {
	if len(s) < minWordSet || len(s) > maxWordSet {
		return false
	}
	filled := 0
	for _, b := range s {
		filled += bits.OnesCount8(b)
	}
	return float64(filled) <= maxWordSetFill*float64(len(s)*8)
}
