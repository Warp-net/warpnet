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
	"crypto/ed25519"
	"fmt"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/docker/go-units"
)

const (
	audioTagsTTL       = 14 * 24 * time.Hour
	publishInterval    = 24 * time.Hour
	republishInterval  = 7 * 24 * time.Hour
	minPublishGap      = 20 * time.Hour
	maxClockDrift      = 10 * time.Minute
	checkPeriod        = 10 * time.Minute
	noPeersCheckPeriod = time.Minute
	syncInterval       = 24 * time.Hour
	maxPageBytes       = 3 * units.MiB
	maxPages           = 100
	loadedAtOnce       = 100
	pagesPause         = 4 * time.Second
	maxAudioTagsBytes  = 64 * units.MiB
	syncedNeighbours   = 3
	maxSyncAttempts    = 30

	ErrMalformedAudioTags warpnet.WarpError = "voices: malformed audio tags"
)

type nodeAudioTags struct {
	userId      string
	nodeId      string
	tagsVersion int
	keySet      keySet
	sentAt      time.Time
}

func readNodeAudioTags(data []byte, now time.Time) (nodeAudioTags, error) {
	var msg event.Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	if msg.Destination != event.NodeAudioTagsTopic {
		return nodeAudioTags{}, fmt.Errorf("%w: destination", ErrMalformedAudioTags)
	}
	latest, earliest := now.Add(maxClockDrift), now.Add(-audioTagsTTL)
	if msg.Timestamp.After(latest) || msg.Timestamp.Before(earliest) {
		return nodeAudioTags{}, fmt.Errorf("%w: time", ErrMalformedAudioTags)
	}
	peerId := warpnet.FromStringToPeerID(msg.NodeId)
	pubKey := warpnet.FromIDToPubKey(peerId)
	if len(pubKey) != ed25519.PublicKeySize {
		return nodeAudioTags{}, fmt.Errorf("%w: node id", ErrMalformedAudioTags)
	}
	if err := security.VerifySignature(pubKey, msg.SigningBytes(), msg.Signature); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	var body event.NodeAudioTags
	if err := json.Unmarshal(msg.Body, &body); err != nil {
		return nodeAudioTags{}, fmt.Errorf("%w: %w", ErrMalformedAudioTags, err)
	}
	keys := keySet(body.Keys)
	if body.UserId == "" || !keys.isValid() {
		return nodeAudioTags{}, fmt.Errorf("%w: keys", ErrMalformedAudioTags)
	}
	return nodeAudioTags{
		userId: body.UserId, nodeId: msg.NodeId, tagsVersion: body.TagsVersion, keySet: keys, sentAt: msg.Timestamp,
	}, nil
}

// listAudioKeys are what others can look for: the audio tags of the voices and the audio itself.
func listAudioKeys(voices []domain.Voice) (keys []string) {
	isListed := map[string]bool{}
	for _, voice := range voices {
		tags := newAudioTags(voice.Speaker, voice.Title)
		forms := listAllForms(tags)
		for _, key := range append(forms, voice.AudioKey) {
			if !isListed[key] {
				isListed[key] = true
				keys = append(keys, key)
			}
		}
	}
	return keys
}
