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

package voicesearch

import (
	"crypto/sha256"
	"encoding/binary"
	"math/bits"
	"slices"
)

const (
	bitsPerKey     = 16
	hashesPerKey   = 11
	minKeySetBytes = 64
	maxKeySetBytes = 128 << 10
	maxKeySetFill  = 0.6

	maxSetKeys = maxKeySetBytes * 8 / bitsPerKey
)

// keySet is a Bloom filter: it may take a missing word for a present one, but never the other way round.
type keySet []byte

type keyHash struct {
	first, step uint64
}

func hashKey(key string) keyHash {
	sum := sha256.Sum256([]byte(key))
	return keyHash{first: binary.BigEndian.Uint64(sum[:8]), step: binary.BigEndian.Uint64(sum[8:16]) | 1}
}

type askedHashes [][]keyHash

func hashAudioTags(tags []audioTag) askedHashes {
	asked := make(askedHashes, 0, len(tags))
	for _, tag := range tags {
		forms := tag.forms()
		formHashes := make([]keyHash, 0, len(forms))
		for _, form := range forms {
			formHashes = append(formHashes, hashKey(form))
		}
		asked = append(asked, formHashes)
	}
	return asked
}

func newKeySet(keys []string) keySet {
	keys = keys[:min(len(keys), maxSetKeys)]
	set := make(keySet, max(minKeySetBytes, (len(keys)*bitsPerKey+7)/8))
	for _, key := range keys {
		hash := hashKey(key)
		for i := range uint64(hashesPerKey) {
			index, mask := set.position(hash, i)
			set[index] |= mask
		}
	}
	return set
}

func (s keySet) position(hash keyHash, i uint64) (index uint64, mask byte) {
	bit := (hash.first + i*hash.step) % (uint64(len(s)) * 8)
	return bit / 8, 1 << (bit % 8)
}

func (s keySet) has(hash keyHash) bool {
	for i := range uint64(hashesPerKey) {
		if index, mask := s.position(hash, i); s[index]&mask == 0 {
			return false
		}
	}
	return true
}

func (s keySet) hasAll(asked askedHashes) bool {
	for _, formHashes := range asked {
		if !slices.ContainsFunc(formHashes, s.has) {
			return false
		}
	}
	return true
}

func (s keySet) isValid() bool {
	if len(s) < minKeySetBytes || len(s) > maxKeySetBytes {
		return false
	}
	filled := 0
	for _, b := range s {
		filled += bits.OnesCount8(b)
	}
	return float64(filled) <= maxKeySetFill*float64(len(s)*8)
}
