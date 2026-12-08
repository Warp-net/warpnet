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
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/video"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/docker/go-units"
	log "github.com/sirupsen/logrus"
)

const (
	maxVideoSize   = units.MiB * 36
	maxVideoLength = time.Minute + 500*time.Millisecond

	ErrTooLargeVideo    warpnet.WarpError = "video is too large: 36 MiB is the maximum"
	ErrTooLongVideo     warpnet.WarpError = "video is too long: 1 minute is the maximum"
	ErrEmptyVideoKey    warpnet.WarpError = "empty video key"
	ErrNoVideoProvided  warpnet.WarpError = "a video must be provided"
	ErrUnsupportedVideo warpnet.WarpError = "unsupported video format: only MP4 and MOV (QuickTime) files are accepted"
)

var acceptedVideoPrefixes = map[string]string{
	"video/mp4":       "data:video/mp4;base64,",
	"video/quicktime": "data:video/quicktime;base64,",
	"video/x-m4v":     "data:video/x-m4v;base64,",
}

type VideoStorer interface {
	SetImage(userId string, image domain.Base64Image) (_ domain.ImageKey, err error)
	GetVideo(userId, key string) (domain.Base64Video, error)
	SetVideo(userId string, video domain.Base64Video) (_ domain.VideoKey, err error)
	SetForeignVideoWithTTL(userId, key string, video domain.Base64Video) error
}

type VideoNodeInformer interface {
	NodeInfo() warpnet.NodeInfo
	ObservedIPs() []string
}

type VideoUserFetcher interface {
	Get(userId string) (user domain.User, err error)
}

type VideoStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

func StreamUploadVideoHandler(
	info VideoNodeInformer,
	privKey ed25519.PrivateKey,
	mediaRepo VideoStorer,
	userRepo VideoUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UploadVideoEvent]()
	return func(input []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(input, ev); err != nil {
			return nil, err
		}
		if ev.Video == "" {
			return nil, ErrNoVideoProvided
		}

		nodeInfo := info.NodeInfo()

		owner, err := userRepo.Get(nodeInfo.OwnerId)
		if err != nil {
			return nil, fmt.Errorf("upload: video: fetching owner: %w", err)
		}

		metadata, err := media_meta.BuildMetadata(nodeInfo, privKey, owner, info.ObservedIPs(), ev.Video)
		if err != nil {
			return nil, err
		}

		video, err := signUploadedVideo(ev.Video, metadata)
		if err != nil {
			return nil, fmt.Errorf("upload: video: %w", err)
		}

		key, err := mediaRepo.SetVideo(metadata.OwnerId, video)
		if err != nil {
			return nil, fmt.Errorf("upload: video: storing media: %w", err)
		}

		resp := event.UploadVideoResponse{Key: string(key)}
		if ev.Poster == "" {
			return resp, nil
		}
		poster, err := media_meta.SignUploadedImage(ev.Poster, metadata)
		if err != nil {
			log.Warnf("upload: video: poster: %v", err)
			return resp, nil
		}
		posterKey, err := mediaRepo.SetImage(metadata.OwnerId, poster)
		if err != nil {
			log.Warnf("upload: video: storing poster: %v", err)
			return resp, nil
		}
		resp.PosterKey = string(posterKey)
		return resp, nil
	}
}

func StreamGetVideoHandler(
	streamer VideoStreamer,
	mediaRepo VideoStorer,
	userRepo VideoUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetVideoEvent]()
	return func(input []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(input, ev); err != nil {
			return nil, fmt.Errorf("get video: unmarshalling event: %w", err)
		}
		if ev.Key == "" {
			return nil, fmt.Errorf("get video: %w", ErrEmptyVideoKey)
		}

		ownNodeInfo := streamer.NodeInfo()
		ownerId := ownNodeInfo.OwnerId
		if ev.UserId == "" {
			ev.UserId = ownerId
		}

		isOwnVideoRequest := ownerId == ev.UserId

		if isOwnVideoRequest {
			video, err := mediaRepo.GetVideo(ev.UserId, ev.Key)
			if errors.Is(err, database.ErrMediaNotFound) || video == "" {
				log.Warnf("get video: key not found: %s", ev.Key)
				return event.GetVideoResponse{File: ""}, nil
			}
			if err != nil {
				return nil, fmt.Errorf("get video: fetching media: %w", err)
			}
			return newVideoResponse(video, ev.Deferred), nil
		}

		u, err := userRepo.Get(ev.UserId)
		if errors.Is(err, database.ErrUserNotFound) {
			video, _ := mediaRepo.GetVideo(ev.UserId, ev.Key)
			return newVideoResponse(video, ev.Deferred), nil
		}
		if err != nil {
			return nil, fmt.Errorf("get video: fetching user: %w", err)
		}

		isOwnAlias := ownNodeInfo.ID.String() == u.NodeId
		if isOwnAlias {
			return event.GetVideoResponse{File: ""}, nil
		}

		if stored, cErr := mediaRepo.GetVideo(ev.UserId, ev.Key); cErr == nil && stored != "" {
			return newVideoResponse(stored, ev.Deferred), nil
		}

		if ev.Deferred {
			return event.GetVideoResponse{File: "", Deferred: true}, nil
		}

		resp, err := streamer.GenericStream(u.NodeId, event.PUBLIC_GET_VIDEO, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return event.GetVideoResponse{File: ""}, nil
		}
		if err != nil {
			return nil, err
		}

		var videoResp event.GetVideoResponse
		if err := json.Unmarshal(resp, &videoResp); err != nil {
			return nil, fmt.Errorf("get video: unmarshalling response: %w", err)
		}

		if err := media_meta.VerifyForeignVideo(u, ev.Key, videoResp.File); err != nil {
			log.Warnf("get video: refused media of %s from node %s: %v", u.Id, u.NodeId, err)
			return event.GetVideoResponse{File: ""}, nil
		}

		if videoResp.File != "" {
			if err := mediaRepo.SetForeignVideoWithTTL(
				u.Id, ev.Key, domain.Base64Video(videoResp.File),
			); err != nil {
				log.Errorf("get video: storing foreign video: %v", err)
			}
		}

		return videoResp, nil
	}
}

func newVideoResponse(video domain.Base64Video, deferred bool) event.GetVideoResponse {
	if deferred {
		return event.GetVideoResponse{
			File:     "",
			Size:     int64(len(video)),
			Deferred: true,
		}
	}
	return event.GetVideoResponse{File: string(video), Size: int64(len(video))}
}

func videoDataPrefix(header string) (string, bool) {
	header = strings.TrimPrefix(header, "data:")
	mime, params, _ := strings.Cut(header, ";")
	if params != "base64" {
		return "", false
	}
	prefix, ok := acceptedVideoPrefixes[strings.ToLower(strings.TrimSpace(mime))]
	return prefix, ok
}

func signUploadedVideo(file string, metadata media_meta.Metadata) (domain.Base64Video, error) {
	header, videoBytes, err := media_meta.SplitDataURI(file)
	if err != nil {
		return "", err
	}

	prefix, ok := videoDataPrefix(header)
	if !ok {
		return "", ErrUnsupportedVideo
	}

	if len(videoBytes) > maxVideoSize {
		return "", ErrTooLargeVideo
	}

	if !video.IsISOBaseMediaFile(videoBytes) {
		return "", ErrUnsupportedVideo
	}

	length, err := video.Duration(videoBytes)
	if err != nil {
		return "", fmt.Errorf("reading length: %w", err)
	}
	if length > maxVideoLength {
		return "", ErrTooLongVideo
	}

	signed, err := signVideo(videoBytes, metadata)
	if err != nil {
		return "", err
	}

	encoded := base64.StdEncoding.EncodeToString(signed)
	return domain.Base64Video(prefix + encoded), nil
}

func signVideo(videoBytes []byte, metadata media_meta.Metadata) ([]byte, error) {
	raw, _, err := media_meta.SplitVideo(videoBytes)
	if err != nil {
		return nil, fmt.Errorf("meta data stripping: %w", err)
	}

	raw, err = video.CloseOpenEndedBox(raw)
	if err != nil {
		return nil, fmt.Errorf("meta data stripping: %w", err)
	}

	raw, err = video.MoveMoovToFront(raw)
	if err != nil {
		return nil, fmt.Errorf("moov moving: %w", err)
	}

	if err := video.HideLocation(raw); err != nil {
		return nil, fmt.Errorf("location hiding: %w", err)
	}

	metadataBytes, err := metadata.Sign(security.ConvertToSHA256(raw))
	if err != nil {
		return nil, fmt.Errorf("meta data signing: %w", err)
	}

	signed, err := media_meta.EmbedInVideo(raw, metadataBytes)
	if err != nil {
		return nil, fmt.Errorf("meta data amending: %w", err)
	}

	if err := media_meta.VerifyVideo(signed, metadata.NodeId, metadata.OwnerId); err != nil {
		return nil, fmt.Errorf("meta data self check: %w", err)
	}
	return signed, nil
}
