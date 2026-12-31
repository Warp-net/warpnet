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

// SignProfile signs what the user wrote about itself, bound to the NodeId of key.
func SignProfile(key ed25519.PrivateKey, user domain.User) (*domain.SignedRecord, error) {
	nodeIds, err := ListNodeIds(key)
	if err != nil {
		return nil, err
	}
	user = copyProfile(user)
	user.NodeId = nodeIds[0]
	return signRecord(key, profileContext, user)
}

// VerifyProfile returns the profile one of nodeIds signed.
func VerifyProfile(record *domain.SignedRecord, nodeIds []string) (domain.User, error) {
	user, err := verifyRecord[domain.User](record, profileContext, nodeIds)
	if err == nil && user.NodeId != record.NodeId {
		return user, ErrBadSignedRecord
	}
	return user, err
}

// SignTweet signs a tweet the way other nodes see it: a sponsored one as its teaser.
func SignTweet(key ed25519.PrivateKey, tweet domain.Tweet) (*domain.SignedRecord, error) {
	tweet = tweet.Teaser()
	tweet.Username, tweet.Network, tweet.Pinned = "", "", false
	tweet.Moderation, tweet.Recommendation, tweet.SignedRecord = nil, nil, nil
	return signRecord(key, tweetContext, tweet)
}

// VerifyTweet returns the tweet one of nodeIds signed.
func VerifyTweet(record *domain.SignedRecord, nodeIds []string) (domain.Tweet, error) {
	return verifyRecord[domain.Tweet](record, tweetContext, nodeIds)
}

// copyProfile keeps only what the user wrote about itself.
func copyProfile(u domain.User) domain.User {
	return domain.User{
		Id:                 u.Id,
		Username:           u.Username,
		Bio:                u.Bio,
		Birthdate:          u.Birthdate,
		AvatarKey:          u.AvatarKey,
		BackgroundImageKey: u.BackgroundImageKey,
		Website:            u.Website,
		Metadata:           u.Metadata,
		LinkedAccounts:     u.LinkedAccounts,
		Locked:             u.Locked,
		CreatedAt:          u.CreatedAt.UTC(),
		UpdatedAt:          u.UpdatedAt,
	}
}

// signRecord keeps the signed text itself: peers merge records and drop fields, so
// it can't be built again from what they keep.
func signRecord(key ed25519.PrivateKey, context string, content any) (*domain.SignedRecord, error) {
	nodeIds, err := ListNodeIds(key)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	return &domain.SignedRecord{
		Body:   string(body),
		NodeId: nodeIds[0],
		Sig:    ed25519.Sign(key, slices.Concat([]byte(context+"\x00"), body)),
	}, nil
}

func verifyRecord[T any](record *domain.SignedRecord, context string, nodeIds []string) (T, error) {
	var content T
	if record == nil || !slices.Contains(nodeIds, record.NodeId) {
		return content, ErrBadSignedRecord
	}
	peerId := warpnet.FromStringToPeerID(record.NodeId)
	publicKey := warpnet.FromIDToPubKey(peerId)
	if len(publicKey) != ed25519.PublicKeySize ||
		!ed25519.Verify(publicKey, []byte(context+"\x00"+record.Body), record.Sig) {
		return content, ErrBadSignedRecord
	}
	return content, json.Unmarshal([]byte(record.Body), &content)
}
