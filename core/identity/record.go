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

// Signer signs what its owner's node gives to other nodes. A record keeps the signed
// text itself: peers merge records and drop fields, so it can't be built again from
// what they keep.
type Signer struct {
	key ed25519.PrivateKey
}

func NewSigner(key ed25519.PrivateKey) *Signer {
	return &Signer{key: key}
}

// SignProfile signs what the user wrote about itself, bound to the signer's NodeId.
func (s *Signer) SignProfile(user domain.User) (*domain.SignedRecord, error) {
	nodeIds, err := ListNodeIds(s.key)
	if err != nil {
		return nil, err
	}
	profile := user.Profile()
	profile.NodeId = nodeIds[0]
	return s.sign(profileContext, profile)
}

// SignTweet signs a tweet the way other nodes see it: a sponsored one as its teaser.
func (s *Signer) SignTweet(tweet domain.Tweet) (*domain.SignedRecord, error) {
	teaser := tweet.Teaser()
	return s.sign(tweetContext, teaser.Content())
}

func (s *Signer) sign(context string, content any) (*domain.SignedRecord, error) {
	nodeIds, err := ListNodeIds(s.key)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	payload := context + "\x00" + string(body)
	return &domain.SignedRecord{
		Body:   string(body),
		NodeId: nodeIds[0],
		Sig:    ed25519.Sign(s.key, []byte(payload)),
	}, nil
}

// Verifier reads the records one of nodeIds signed.
type Verifier struct {
	nodeIds []string
}

func NewVerifier(nodeIds ...string) *Verifier {
	return &Verifier{nodeIds: nodeIds}
}

func (v *Verifier) VerifyProfile(record *domain.SignedRecord) (domain.User, error) {
	if err := v.verify(profileContext, record); err != nil {
		return domain.User{}, err
	}
	var user domain.User
	if err := json.Unmarshal([]byte(record.Body), &user); err != nil {
		return domain.User{}, err
	}
	if user.NodeId != record.NodeId {
		return domain.User{}, ErrBadSignedRecord
	}
	return user, nil
}

func (v *Verifier) VerifyTweet(record *domain.SignedRecord) (domain.Tweet, error) {
	if err := v.verify(tweetContext, record); err != nil {
		return domain.Tweet{}, err
	}
	var tweet domain.Tweet
	err := json.Unmarshal([]byte(record.Body), &tweet)
	return tweet, err
}

func (v *Verifier) verify(context string, record *domain.SignedRecord) error {
	if record == nil || !slices.Contains(v.nodeIds, record.NodeId) {
		return ErrBadSignedRecord
	}
	peerId := warpnet.FromStringToPeerID(record.NodeId)
	publicKey := warpnet.FromIDToPubKey(peerId)
	payload := context + "\x00" + record.Body
	if len(publicKey) != ed25519.PublicKeySize || !ed25519.Verify(publicKey, []byte(payload), record.Sig) {
		return ErrBadSignedRecord
	}
	return nil
}
