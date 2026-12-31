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
	slowRequestTime   = 10 * time.Second
	slowRequestsLimit = 3
)

type MediaStorer interface {
	GetImage(userId, key string) (domain.Base64Image, error)
	SetImage(userId string, img domain.Base64Image) (domain.ImageKey, error)
}

type imageRestorer struct {
	peers *peerClient
	repo  MediaStorer
}

type imageSource struct {
	peer         string
	slowRequests int // that brought no image
}

func (r *imageRestorer) restore(user domain.User, tweets []domain.Tweet, peers []string, deadline time.Time) error {
	sources := make([]*imageSource, 0, len(peers))
	for _, peer := range peers {
		sources = append(sources, &imageSource{peer: peer})
	}
	for _, key := range r.listMissingKeys(user, tweets) {
		image := r.requestFromAny(sources, user, key, deadline)
		if image == "" {
			continue
		}
		if _, err := r.repo.SetImage(user.Id, image); err != nil {
			return err
		}
	}
	return nil
}

func (r *imageRestorer) listMissingKeys(user domain.User, tweets []domain.Tweet) []string {
	keys := []string{user.AvatarKey, user.BackgroundImageKey}
	for _, tweet := range tweets {
		keys = append(keys, tweet.ImageKeys...)
	}
	slices.Sort(keys)
	return slices.DeleteFunc(slices.Compact(keys), func(key string) bool {
		stored, err := r.repo.GetImage(user.Id, key)
		return key == "" || (err == nil && stored != "")
	})
}

func (r *imageRestorer) requestFromAny(
	sources []*imageSource, user domain.User, key string, deadline time.Time,
) domain.Base64Image {
	for _, source := range sources {
		if source.slowRequests >= slowRequestsLimit || time.Now().After(deadline) {
			continue
		}
		asked := time.Now()
		image, err := r.request(source.peer, user, key)
		if err != nil {
			log.Debugf("restore: image %s from %s: %v", key, source.peer, err)
		}
		if err == nil && image != "" {
			return image
		}
		if time.Since(asked) > slowRequestTime {
			source.slowRequests++
		}
	}
	return ""
}

// request returns the peer's copy when one of the user's NodeIds signed it.
func (r *imageRestorer) request(peer string, user domain.User, key string) (domain.Base64Image, error) {
	var image event.GetImageResponse
	request := event.GetImageEvent{UserId: user.Id, Key: key}
	if err := r.peers.request(peer, event.PUBLIC_GET_IMAGE, request, &image); err != nil || image.File == "" {
		return "", err
	}
	return domain.Base64Image(image.File), media_meta.VerifyForeignImage(user, key, image.File)
}
