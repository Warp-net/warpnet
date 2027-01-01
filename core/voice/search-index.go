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
	"sync"
	"time"

	"github.com/Warp-net/warpnet/domain"
)

const indexTTL = 15 * time.Second

type SearchStorer interface {
	ListKnownVoices() ([]domain.Voice, error)
}

type indexedVoice struct {
	voice     domain.Voice
	titleTags []audioTag
	nameTags  []audioTag
}

// searchIndex keeps the tags of the stored voices between searches that follow each other.
type searchIndex struct {
	repo SearchStorer

	mx        sync.Mutex
	voices    []indexedVoice
	indexedAt time.Time
}

func newSearchIndex(repo SearchStorer) *searchIndex {
	return &searchIndex{repo: repo}
}

func (i *searchIndex) list() ([]indexedVoice, error) {
	i.mx.Lock()
	defer i.mx.Unlock()
	if time.Since(i.indexedAt) < indexTTL {
		return i.voices, nil
	}
	voices, err := i.repo.ListKnownVoices()
	if err != nil {
		return nil, err
	}
	i.voices, i.indexedAt = indexVoices(voices), time.Now()
	return i.voices, nil
}

func indexVoices(voices []domain.Voice) []indexedVoice {
	indexed := make([]indexedVoice, 0, len(voices))
	for _, voice := range voices {
		indexed = append(indexed, indexedVoice{
			voice: voice, titleTags: newAudioTags(voice.Title), nameTags: newAudioTags(voice.Speaker, voice.Title),
		})
	}
	return indexed
}

func findMatching(query []audioTag, voices []indexedVoice) (matching []indexedVoice) {
	for _, candidate := range voices {
		if isMatching(query, candidate.nameTags) {
			matching = append(matching, candidate)
		}
	}
	return matching
}
