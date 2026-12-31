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
	"slices"
	"time"

	media_meta "github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const (
	imagesDeadline    = 25 * time.Minute
	slowRequestTime   = 10 * time.Second
	slowRequestsLimit = 3
)

// restoreImages stores the images of the profile and the tweets this node lacks. A
// copy counts only when one of the user's NodeIds signed it.
func (r *Restorer) restoreImages(peers []string, user domain.User, tweets []domain.Tweet, start time.Time) error {
	keys := []string{user.AvatarKey, user.BackgroundImageKey}
	for _, tweet := range tweets {
		keys = append(keys, tweet.ImageKeys...)
	}

	slowRequests := map[string]int{}
	for _, key := range slices.Compact(slices.Sorted(slices.Values(keys))) {
		if stored, err := r.mediaRepo.GetImage(user.Id, key); key == "" || (err == nil && stored != "") {
			continue
		}
		for _, peer := range peers {
			// leave out a peer that was slow for nothing too often
			if slowRequests[peer] >= slowRequestsLimit || time.Since(start) > imagesDeadline {
				continue
			}
			asked := time.Now()
			var image event.GetImageResponse
			err := r.requestPeer(peer, event.PUBLIC_GET_IMAGE, event.GetImageEvent{UserId: user.Id, Key: key}, &image)
			if err == nil && image.File != "" {
				err = media_meta.VerifyForeignImage(user, key, image.File)
			}
			if err == nil && image.File != "" {
				if _, err := r.mediaRepo.SetImage(user.Id, domain.Base64Image(image.File)); err != nil {
					return err
				}
				break
			}
			if err != nil {
				log.Debugf("restore: image %s from %s: %v", key, peer, err)
			}
			if time.Since(asked) > slowRequestTime {
				slowRequests[peer]++
			}
		}
	}
	return nil
}
