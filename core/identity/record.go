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

package identity

import (
	"crypto/ed25519"
	"slices"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
)

const ErrBadSignedRecord = warpnet.WarpError("the record is not signed by the user's node")

const (
	profileContext = "warpnet/signed-profile/v1"
	tweetContext   = "warpnet/signed-tweet/v1"
)

// Record is a profile or a tweet in the text its author's node signed. It keeps the
// text itself: peers merge records and drop fields, so it can't be built again from
// what they keep.
type Record domain.SignedRecord

// SignProfile fills the record with what the user wrote about itself, bound to the
// NodeId of key.
func (r *Record) SignProfile(key ed25519.PrivateKey, user domain.User) error {
	nodeIds, err := ListNodeIds(key)
	if err != nil {
		return err
	}
	profile := user.Profile()
	profile.NodeId = nodeIds[0]
	return r.sign(key, profileContext, profile)
}

// SignTweet fills the record with a tweet the way other nodes see it: a sponsored one
// as its teaser.
func (r *Record) SignTweet(key ed25519.PrivateKey, tweet domain.Tweet) error {
	tweet = tweet.Teaser()
	tweet.Username, tweet.Network, tweet.Pinned = "", "", false
	tweet.Moderation, tweet.Recommendation, tweet.SignedRecord = nil, nil, nil
	return r.sign(key, tweetContext, tweet)
}

// VerifyProfile returns the profile one of nodeIds signed.
func (r *Record) VerifyProfile(nodeIds []string) (user domain.User, err error) {
	if err := r.verify(profileContext, nodeIds); err != nil {
		return user, err
	}
	if err := json.Unmarshal([]byte(r.Body), &user); err != nil {
		return user, err
	}
	if user.NodeId != r.NodeId {
		return user, ErrBadSignedRecord
	}
	return user, nil
}

// VerifyTweet returns the tweet one of nodeIds signed.
func (r *Record) VerifyTweet(nodeIds []string) (tweet domain.Tweet, err error) {
	if err := r.verify(tweetContext, nodeIds); err != nil {
		return tweet, err
	}
	return tweet, json.Unmarshal([]byte(r.Body), &tweet)
}

func (r *Record) sign(key ed25519.PrivateKey, context string, content any) error {
	nodeIds, err := ListNodeIds(key)
	if err != nil {
		return err
	}
	body, err := json.Marshal(content)
	if err != nil {
		return err
	}
	r.Body, r.NodeId = string(body), nodeIds[0]
	r.Sig = ed25519.Sign(key, r.buildPayload(context))
	return nil
}

func (r *Record) verify(context string, nodeIds []string) error {
	if r == nil || !slices.Contains(nodeIds, r.NodeId) {
		return ErrBadSignedRecord
	}
	peerId := warpnet.FromStringToPeerID(r.NodeId)
	publicKey := warpnet.FromIDToPubKey(peerId)
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, r.buildPayload(context), r.Sig) {
		return ErrBadSignedRecord
	}
	return nil
}

func (r *Record) buildPayload(context string) []byte {
	return []byte(context + "\x00" + r.Body)
}
