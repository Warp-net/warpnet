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

// Voices are the parts that work with voices over the same storage. Each of them does one thing.
type Voices struct {
	Library   *Library
	Copies    *Copies
	Downloads *Downloads
	Audio     *AudioReader
	Foreign   *ForeignVoices
	Searcher  *Searcher
	Peers     *SearchPeers
	Updates   *Updates
	Status    *Status
}

type Storer interface {
	LibraryStorer
	CopyStorer
	HoldersStorer
	AudioStorer
	ForeignStorer
	SearchStorer
	UpdatesStorer
}

type UsersReader interface {
	UserFetcher
	NodeUserFetcher
}

func NewVoices(
	ownerId string,
	repo Storer,
	users UsersReader,
	follows FollowsReader,
	blocks BlocksReader,
	peers PeersLister,
	dbPath string,
) *Voices {
	space := newDiskSpace(dbPath)
	copied := newCopiedVoices(ownerId, repo)
	marks := newOwnMarks(ownerId, repo, copied)
	circle := newCircle(ownerId, follows, blocks)
	downloads := newDownloads(newHolders(ownerId, repo, users), copied)
	return &Voices{
		Library:   newLibrary(ownerId, repo, space, marks),
		Copies:    newCopies(ownerId, repo, space, downloads, copied),
		Downloads: downloads,
		Audio:     newAudioReader(ownerId, repo, downloads),
		Foreign:   newForeignVoices(repo, marks),
		Searcher:  newSearcher(ownerId, repo, circle, marks),
		Peers:     newSearchPeers(peers, users, circle),
		Updates:   newUpdates(ownerId, repo, circle, marks),
		Status:    &Status{},
	}
}
