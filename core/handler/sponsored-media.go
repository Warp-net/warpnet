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

package handler

import (
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	ErrEmptySponsoredImageKey warpnet.WarpError = "empty image key"
	ErrEmptySponsoredVideoKey warpnet.WarpError = "empty video key"
)

type SponsoredMediaStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type SponsoredMediaFetcher interface {
	GetImage(userId, key string) (domain.Base64Image, error)
	GetVideo(userId, key string) (domain.Base64Video, error)
}

type SponsoredMediaCopyStorer interface {
	GetCopy(userId, key string) (domain.MediaCopy, error)
	GetImage(userId, key string) (domain.Base64Image, error)
	SetForeignImageWithTTL(userId, key string, img domain.Base64Image) error
	GetVideo(userId, key string) (domain.Base64Video, error)
	SetForeignVideoWithTTL(userId, key string, video domain.Base64Video) error
}

type SponsoredMediaUserFetcher interface {
	Get(userId string) (domain.User, error)
	Create(user domain.User) (domain.User, error)
	Update(userId string, user domain.User) (domain.User, error)
}

func StreamGetSponsoredImageHandler(
	streamer SponsoredMediaStreamer,
	identityKey ed25519.PrivateKey,
	mediaRepo SponsoredMediaFetcher,
	copyRepo SponsoredMediaCopyStorer,
	userRepo SponsoredMediaUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetImageEvent]()
	return func(input []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(input, ev); err != nil {
			return nil, fmt.Errorf("get sponsored image: unmarshalling event: %w", err)
		}
		if ev.Key == "" {
			return nil, fmt.Errorf("get sponsored image: %w", ErrEmptySponsoredImageKey)
		}

		ownNodeInfo := streamer.NodeInfo()
		ownerId := ownNodeInfo.OwnerId
		if ev.UserId == "" {
			ev.UserId = ownerId
		}

		if ev.UserId == ownerId {
			c, err := copyRepo.GetCopy(ownerId, ev.Key)
			if err != nil {
				return nil, fmt.Errorf("get sponsored image: fetching copy: %w", err)
			}
			if _, err := authorship.VerifyActor(userRepo, streamer, s, c.BuyerId); err != nil {
				return nil, fmt.Errorf("get sponsored image: %w", err)
			}
			original, err := mediaRepo.GetImage(ownerId, c.OriginalKey)
			if err != nil {
				return nil, fmt.Errorf("get sponsored image: fetching original: %w", err)
			}
			signer := media_meta.Metadata{PrivKey: identityKey, NodeId: ownNodeInfo.ID.String(), OwnerId: ownerId}
			img, err := media_meta.BuildImageCopy(string(original), c, signer)
			if err != nil {
				return nil, fmt.Errorf("get sponsored image: building copy: %w", err)
			}
			return event.GetImageResponse{File: img}, nil
		}

		isOwnRequest := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if !isOwnRequest {
			return event.GetImageResponse{File: ""}, nil
		}

		if stored, err := copyRepo.GetImage(ev.UserId, ev.Key); err == nil && stored != "" {
			return event.GetImageResponse{File: string(stored)}, nil
		}

		u, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, fmt.Errorf("get sponsored image: fetching user: %w", err)
		}
		if u.NodeId == "" || u.NodeId == ownNodeInfo.ID.String() {
			return event.GetImageResponse{File: ""}, nil
		}

		resp, err := streamer.GenericStream(u.NodeId, event.PUBLIC_GET_SPONSORED_IMAGE, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return event.GetImageResponse{File: ""}, nil
		}
		if err != nil {
			return nil, err
		}

		var imgResp event.GetImageResponse
		if err := json.Unmarshal(resp, &imgResp); err != nil {
			return nil, fmt.Errorf("get sponsored image: unmarshalling response: %w", err)
		}

		if err := media_meta.VerifyForeignImage(u, ev.Key, imgResp.File); err != nil {
			log.Warnf("get sponsored image: refused media of %s from node %s: %v", u.Id, u.NodeId, err)
			return event.GetImageResponse{File: ""}, nil
		}

		if imgResp.File != "" {
			if err := copyRepo.SetForeignImageWithTTL(
				u.Id, ev.Key, domain.Base64Image(imgResp.File),
			); err != nil {
				log.Errorf("get sponsored image: storing copy: %v", err)
			}
		}

		return imgResp, nil
	}
}

func StreamGetSponsoredVideoHandler(
	streamer SponsoredMediaStreamer,
	identityKey ed25519.PrivateKey,
	mediaRepo SponsoredMediaFetcher,
	copyRepo SponsoredMediaCopyStorer,
	userRepo SponsoredMediaUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetVideoEvent]()
	return func(input []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(input, ev); err != nil {
			return nil, fmt.Errorf("get sponsored video: unmarshalling event: %w", err)
		}
		if ev.Key == "" {
			return nil, fmt.Errorf("get sponsored video: %w", ErrEmptySponsoredVideoKey)
		}

		ownNodeInfo := streamer.NodeInfo()
		ownerId := ownNodeInfo.OwnerId
		if ev.UserId == "" {
			ev.UserId = ownerId
		}

		if ev.UserId == ownerId {
			c, err := copyRepo.GetCopy(ownerId, ev.Key)
			if err != nil {
				return nil, fmt.Errorf("get sponsored video: fetching copy: %w", err)
			}
			if _, err := authorship.VerifyActor(userRepo, streamer, s, c.BuyerId); err != nil {
				return nil, fmt.Errorf("get sponsored video: %w", err)
			}
			original, err := mediaRepo.GetVideo(ownerId, c.OriginalKey)
			if err != nil {
				return nil, fmt.Errorf("get sponsored video: fetching original: %w", err)
			}
			signer := media_meta.Metadata{PrivKey: identityKey, NodeId: ownNodeInfo.ID.String(), OwnerId: ownerId}
			video, err := media_meta.BuildVideoCopy(string(original), c, signer)
			if err != nil {
				return nil, fmt.Errorf("get sponsored video: building copy: %w", err)
			}
			return buildSponsoredVideoResponse(domain.Base64Video(video), ev.Deferred), nil
		}

		isOwnRequest := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if !isOwnRequest {
			return event.GetVideoResponse{File: ""}, nil
		}

		if stored, err := copyRepo.GetVideo(ev.UserId, ev.Key); err == nil && stored != "" {
			return buildSponsoredVideoResponse(stored, ev.Deferred), nil
		}

		u, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, fmt.Errorf("get sponsored video: fetching user: %w", err)
		}
		if u.NodeId == "" || u.NodeId == ownNodeInfo.ID.String() {
			return event.GetVideoResponse{File: ""}, nil
		}
		if ev.Deferred {
			return event.GetVideoResponse{File: "", Deferred: true}, nil
		}

		resp, err := streamer.GenericStream(u.NodeId, event.PUBLIC_GET_SPONSORED_VIDEO, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return event.GetVideoResponse{File: ""}, nil
		}
		if err != nil {
			return nil, err
		}

		var videoResp event.GetVideoResponse
		if err := json.Unmarshal(resp, &videoResp); err != nil {
			return nil, fmt.Errorf("get sponsored video: unmarshalling response: %w", err)
		}

		if err := media_meta.VerifyForeignVideo(u, ev.Key, videoResp.File); err != nil {
			log.Warnf("get sponsored video: refused media of %s from node %s: %v", u.Id, u.NodeId, err)
			return event.GetVideoResponse{File: ""}, nil
		}

		if videoResp.File != "" {
			if err := copyRepo.SetForeignVideoWithTTL(
				u.Id, ev.Key, domain.Base64Video(videoResp.File),
			); err != nil {
				log.Errorf("get sponsored video: storing copy: %v", err)
			}
		}

		return videoResp, nil
	}
}

func buildSponsoredVideoResponse(video domain.Base64Video, deferred bool) event.GetVideoResponse {
	if deferred {
		return event.GetVideoResponse{
			File:     "",
			Size:     int64(len(video)),
			Deferred: true,
		}
	}
	return event.GetVideoResponse{File: string(video), Size: int64(len(video))}
}
