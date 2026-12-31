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
	"cmp"
	"slices"

	"github.com/Warp-net/warpnet/domain"
)

type foundVoice struct {
	voice    domain.Voice
	holders  int
	isExact  bool
	isFriend bool
}

func isExactName(query []word, known knownVoice) bool {
	isSame := func(words []word) bool {
		return len(words) == len(query) && !slices.ContainsFunc(words, func(w word) bool {
			return !slices.ContainsFunc(query, func(asked word) bool { return asked.full == w.full })
		})
	}
	return isSame(known.title) || isSame(known.words)
}

func mergeAndRank(
	query []word, voices []knownVoice, countHolders func(audioKey string) int, isFriend func(userId string) bool,
) []domain.Voice {
	var (
		found  []foundVoice
		places = map[string]int{}
		owners = map[string]map[string]bool{}
	)
	for _, known := range voices {
		voice, key := known.voice, known.voice.AudioKey
		if owners[key] == nil {
			owners[key] = map[string]bool{}
		}
		owners[key][voice.UserId] = true
		f := foundVoice{voice: voice, isExact: isExactName(query, known), isFriend: isFriend(voice.UserId)}
		place, isKnown := places[key]
		if !isKnown {
			places[key] = len(found)
			found = append(found, f)
			continue
		}
		if f.isExact && !found[place].isExact {
			f.isFriend = f.isFriend || found[place].isFriend
			found[place] = f
		}
	}
	slices.SortStableFunc(found, func(a, b foundVoice) int { return compareFlags(a.isExact, b.isExact) })
	found = found[:min(len(found), maxFoundVoices)]
	for i := range found {
		key := found[i].voice.AudioKey
		found[i].holders = max(countHolders(key), len(owners[key]))
	}
	slices.SortStableFunc(found, func(a, b foundVoice) int {
		return cmp.Or(
			compareFlags(a.isExact, b.isExact), cmp.Compare(b.holders, a.holders), compareFlags(a.isFriend, b.isFriend),
		)
	})
	ranked := make([]domain.Voice, 0, len(found))
	for _, f := range found {
		f.voice.Holders = f.holders
		ranked = append(ranked, f.voice)
	}
	return ranked
}

func compareFlags(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}
