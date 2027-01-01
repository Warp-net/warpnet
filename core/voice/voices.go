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

// Voices is all that a node can do with voices. Inside each part does one thing and has a state of its own.
type Voices struct {
	*library
	*copies
	*downloads
	*audioReader
	*foreignVoices
	*searcher
	*searchPeers
	*updates
	*status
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
		library:       newLibrary(ownerId, repo, space, marks),
		copies:        newCopies(ownerId, repo, space, downloads, copied),
		downloads:     downloads,
		audioReader:   newAudioReader(ownerId, repo, downloads),
		foreignVoices: newForeignVoices(repo, marks),
		searcher:      newSearcher(ownerId, repo, circle, marks),
		searchPeers:   newSearchPeers(peers, users, circle),
		updates:       newUpdates(ownerId, repo, circle, marks),
		status:        &status{},
	}
}
