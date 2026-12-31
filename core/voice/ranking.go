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

func isExactName(query []audioTag, found indexedVoice) bool {
	return hasOnlyTags(query, found.titleTags) || hasOnlyTags(query, found.nameTags)
}

func hasOnlyTags(query, tags []audioTag) bool {
	if len(tags) != len(query) {
		return false
	}
	for _, tag := range tags {
		if !slices.ContainsFunc(query, func(asked audioTag) bool { return asked.spelling == tag.spelling }) {
			return false
		}
	}
	return true
}

func mergeAndRank(
	query []audioTag, voices []indexedVoice, countHolders func(audioKey string) int, isFriend func(userId string) bool,
) []domain.Voice {
	var (
		found         []foundVoice
		indexByAudio  = map[string]int{}
		ownersByAudio = map[string]map[string]bool{}
	)
	for _, candidate := range voices {
		voice, audioKey := candidate.voice, candidate.voice.AudioKey
		if ownersByAudio[audioKey] == nil {
			ownersByAudio[audioKey] = map[string]bool{}
		}
		ownersByAudio[audioKey][voice.UserId] = true
		f := foundVoice{voice: voice, isExact: isExactName(query, candidate), isFriend: isFriend(voice.UserId)}
		index, isRepeated := indexByAudio[audioKey]
		if !isRepeated {
			indexByAudio[audioKey] = len(found)
			found = append(found, f)
			continue
		}
		if f.isExact && !found[index].isExact {
			f.isFriend = f.isFriend || found[index].isFriend
			found[index] = f
		}
	}
	slices.SortStableFunc(found, func(a, b foundVoice) int { return compareTrueFirst(a.isExact, b.isExact) })
	found = found[:min(len(found), maxFoundVoices)]
	for i := range found {
		audioKey := found[i].voice.AudioKey
		found[i].holders = max(countHolders(audioKey), len(ownersByAudio[audioKey]))
	}
	slices.SortStableFunc(found, func(a, b foundVoice) int {
		return cmp.Or(
			compareTrueFirst(a.isExact, b.isExact), cmp.Compare(b.holders, a.holders), compareTrueFirst(a.isFriend, b.isFriend),
		)
	})
	ranked := make([]domain.Voice, 0, len(found))
	for _, f := range found {
		f.voice.Holders = f.holders
		ranked = append(ranked, f.voice)
	}
	return ranked
}

func compareTrueFirst(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}
