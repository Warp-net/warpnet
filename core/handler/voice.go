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
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
)

const (
	ErrEmptyVoiceTitle warpnet.WarpError = "The voice message needs a title"
	ErrEmptyAlbumTitle warpnet.WarpError = "The album needs a name"
	ErrEmptyVoiceId    warpnet.WarpError = "voices: empty voice id"
	ErrEmptyVoiceOwner warpnet.WarpError = "voices: empty voice owner"
	ErrEmptyVoiceAudio warpnet.WarpError = "voices: empty audio key"
)

type VoiceStorer interface {
	EditVoice(edited domain.Voice) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	MoveVoice(userId, voiceId, beforeId string) error
	DeleteVoice(userId, voiceId string) error
	RenameAlbum(userId, speaker, album, title string) error
}

type VoiceLibrary interface {
	Upload(fileName string, data []byte) (voice domain.Voice, isDuplicate bool, err error)
	ListVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	GetAudio(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error)
	GetStoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	Copy(source domain.Voice) (voice domain.Voice, isDuplicate bool, err error)
	AddUpdate(authorId string, voices []domain.Voice) error
	ListUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error)
	SetStatus(voice *domain.Voice) error
	GetOwnStatus() *domain.Voice
	GetStatus(userId string) (*domain.Voice, error)
}

type VoiceOwnerFetcher interface {
	GetOwner() domain.Owner
}

type VoiceUserFetcher interface {
	Get(userId string) (domain.User, error)
}

type VoiceNodeInformer interface {
	NodeInfo() warpnet.NodeInfo
}

func StreamUploadVoiceHandler(library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.UploadVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		voice, isDuplicate, err := library.Upload(ev.FileName, ev.Data)
		if err != nil {
			return nil, err
		}
		return event.UploadVoiceResponse{Voice: voice, IsDuplicate: isDuplicate}, nil
	}
}

func StreamEditVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.EditVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		title := audio.CleanName(ev.Title)
		if title == "" {
			return nil, ErrEmptyVoiceTitle
		}
		owner := ownerFetcher.GetOwner()
		return repo.EditVoice(domain.Voice{
			Id:      ev.VoiceId,
			UserId:  owner.UserId,
			Speaker: audio.CleanName(ev.Speaker),
			Title:   title,
			Album:   audio.CleanName(ev.Album),
		})
	}
}

func StreamMoveVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.MoveVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		owner := ownerFetcher.GetOwner()
		if err := repo.MoveVoice(owner.UserId, ev.VoiceId, ev.BeforeId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamDeleteVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.DeleteVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		owner := ownerFetcher.GetOwner()
		if err := repo.DeleteVoice(owner.UserId, ev.VoiceId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamCopyVoiceHandler(library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.CopyVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		voice, isDuplicate, err := library.Copy(ev.Voice)
		if err != nil {
			return nil, err
		}
		return event.CopyVoiceResponse{Voice: voice, IsDuplicate: isDuplicate}, nil
	}
}

func StreamGetVoicesHandler(nodeInformer VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		ownNodeInfo := nodeInformer.NodeInfo()
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil {
			return library.ListVoices(ev.UserId, ev.Limit, ev.Cursor)
		}
		if ev.UserId != ownNodeInfo.OwnerId {
			return event.VoicesResponse{UserId: ev.UserId, Voices: []domain.Voice{}, Cursor: event.EndCursor}, nil
		}
		voices, total, cursor, err := repo.ListReadyVoices(ev.UserId, ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}
		return event.VoicesResponse{UserId: ev.UserId, Voices: voices, Total: total, Cursor: cursor}, nil
	}
}

func StreamGetVoiceHandler(nodeInformer VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		ownNodeInfo := nodeInformer.NodeInfo()
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil {
			return library.GetVoice(ev.UserId, ev.VoiceId)
		}
		if ev.UserId != ownNodeInfo.OwnerId {
			return nil, database.ErrVoiceNotFound
		}
		voice, err := repo.GetVoice(ev.UserId, ev.VoiceId)
		if err != nil {
			return nil, err
		}
		if voice.IsCopying {
			return nil, database.ErrVoiceNotFound
		}
		return voice, nil
	}
}

func StreamGetVoiceAudioHandler(nodeInformer VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceAudioEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.AudioKey == "" {
			return nil, ErrEmptyVoiceAudio
		}
		ownNodeInfo := nodeInformer.NodeInfo()
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil {
			return library.GetAudio(ev.UserId, ev.AudioKey, ev.Offset)
		}
		voice, err := repo.FindVoiceByAudio(ownNodeInfo.OwnerId, ev.AudioKey)
		if err != nil {
			return nil, err
		}
		if voice.IsCopying {
			return nil, database.ErrVoiceNotFound
		}
		return library.GetStoredAudio(ev.AudioKey, ev.Offset)
	}
}

const (
	maxQueryLetters = 200

	ErrLongSearchQuery warpnet.WarpError = "The search text is too long"
)

type VoiceSearcher interface {
	SearchLocal(query string) (event.FoundVoicesResponse, error)
	SearchNetwork(query string) (event.FoundVoicesResponse, error)
	SearchOwn(query string, isLastUnfinished bool) (event.SearchVoicesResponse, error)
	ListNodeAudioTags(since time.Time, cursor string) (event.NodeAudioTagsResponse, error)
}

func StreamSearchVoicesHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		if ev.IsNetwork {
			return searcher.SearchNetwork(ev.Query)
		}
		return searcher.SearchLocal(ev.Query)
	}
}

func StreamSearchOwnVoicesHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		return searcher.SearchOwn(ev.Query, ev.IsLastPartial)
	}
}

func StreamGetNodeAudioTagsHandler(searcher VoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetNodeAudioTagsEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		return searcher.ListNodeAudioTags(ev.Since, ev.Cursor)
	}
}

func StreamRenameAlbumHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.RenameAlbumEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		title := audio.CleanName(ev.Title)
		if title == "" || ev.Album == "" {
			return nil, ErrEmptyAlbumTitle
		}
		owner := ownerFetcher.GetOwner()
		if err := repo.RenameAlbum(owner.UserId, ev.Speaker, ev.Album, title); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamDeleteAlbumHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.DeleteAlbumEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.Album == "" {
			return nil, ErrEmptyAlbumTitle
		}
		owner := ownerFetcher.GetOwner()
		if err := repo.RenameAlbum(owner.UserId, ev.Speaker, ev.Album, ""); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamVoiceUpdateHandler(userRepo VoiceUserFetcher, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.VoiceUpdateEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		author, _ := userRepo.Get(ev.UserId)
		if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
			return nil, err
		}
		if err := library.AddUpdate(ev.UserId, ev.Voices); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceUpdatesHandler(library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceUpdatesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		return library.ListUpdates(ev.Limit, ev.Cursor)
	}
}

func StreamSetVoiceStatusHandler(library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SetVoiceStatusEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if err := library.SetStatus(ev.Voice); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceStatusHandler(nodeInformer VoiceNodeInformer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceStatusEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		ownNodeInfo := nodeInformer.NodeInfo()
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil {
			voice, err := library.GetStatus(ev.UserId)
			if err != nil {
				return nil, err
			}
			return event.VoiceStatusResponse{UserId: ev.UserId, Voice: voice}, nil
		}
		if ev.UserId != ownNodeInfo.OwnerId {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}
		return event.VoiceStatusResponse{UserId: ev.UserId, Voice: library.GetOwnStatus()}, nil
	}
}
