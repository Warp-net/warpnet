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

package restore

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

const noSigner = -1

// tweetVersion is a tweet as some of the peers keep it.
type tweetVersion struct {
	tweet       domain.Tweet
	content     string
	changedAt   time.Time
	signerIndex int // of the signer among the user's NodeIds
	peersCount  int
}

func newTweetVersion(tweet domain.Tweet, user domain.User) (*tweetVersion, error) {
	version := &tweetVersion{tweet: tweet.Content(), signerIndex: noSigner, peersCount: 1}
	nodeIds := user.ListNodeIds()
	verifier := identity.NewVerifier(nodeIds...)
	signedTweet, err := verifier.VerifyTweet(tweet.SignedRecord)
	if err == nil && signedTweet.Id == tweet.Id && signedTweet.UserId == tweet.UserId {
		version.tweet = signedTweet.Content()
		// the last one: an old login and password bring their NodeId back
		for index, nodeId := range nodeIds {
			if nodeId == tweet.SignedRecord.NodeId {
				version.signerIndex = index
			}
		}
	}

	version.changedAt = version.tweet.CreatedAt
	if version.tweet.UpdatedAt != nil {
		version.changedAt = *version.tweet.UpdatedAt
	}
	if !version.isSigned() {
		version.tweet.UpdatedAt = nil
	}
	version.tweet.Username = user.Username

	content, err := json.Marshal(version.tweet)
	version.content = string(content)
	return version, err
}

func (v *tweetVersion) isSigned() bool {
	return v.signerIndex != noSigner
}

// compare puts first the newest version the latest NodeId signed, and with no
// signatures the one most peers keep.
func (v *tweetVersion) compare(other *tweetVersion) int {
	if !v.isSigned() && !other.isSigned() {
		return cmp.Compare(other.peersCount, v.peersCount)
	}
	return cmp.Or(cmp.Compare(other.signerIndex, v.signerIndex), other.changedAt.Compare(v.changedAt))
}

// tweetVersions: tweet id -> content -> version
type tweetVersions map[string]map[string]*tweetVersion

func (v tweetVersions) add(version *tweetVersion) {
	// peers keep only the price of a sponsored tweet, so there is nothing to restore
	if version.tweet.IsSponsored() {
		return
	}
	versions, ok := v[version.tweet.Id]
	if !ok {
		versions = map[string]*tweetVersion{}
		v[version.tweet.Id] = versions
	}
	knownVersion, ok := versions[version.content]
	if !ok {
		versions[version.content] = version
		return
	}
	knownVersion.signerIndex = max(knownVersion.signerIndex, version.signerIndex)
	knownVersion.peersCount++
}

// pickBest leaves out an unsigned tweet that as many peers keep in another version.
func (v tweetVersions) pickBest() (signedTweets, unsignedTweets []domain.Tweet) {
	for _, versions := range v {
		sortedVersions := slices.SortedFunc(maps.Values(versions), (*tweetVersion).compare)
		bestVersion := sortedVersions[0]
		isTied := len(sortedVersions) > 1 && bestVersion.peersCount == sortedVersions[1].peersCount
		switch {
		case bestVersion.isSigned():
			signedTweets = append(signedTweets, bestVersion.tweet)
		case !isTied:
			unsignedTweets = append(unsignedTweets, bestVersion.tweet)
		}
	}
	return signedTweets, unsignedTweets
}
