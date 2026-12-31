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
	UpdateVoice(userId, voiceId string, change func(voice *domain.Voice)) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	MoveVoice(userId, voiceId, beforeId string) error
	DeleteVoice(userId, voiceId string) error
	RenameAlbum(userId, speaker, album, title string) error
}

type VoiceLibrary interface {
	Upload(fileName string, data []byte) (voice domain.Voice, isDuplicate bool, err error)
	Voices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	Voice(userId, voiceId string) (domain.Voice, error)
	Sound(userId, audioKey string, offset int64) (event.VoiceSoundResponse, error)
	StoredSound(audioKey string, offset int64) (event.VoiceSoundResponse, error)
	Copy(card domain.Voice) (voice domain.Voice, isDuplicate bool, err error)
	AddUpdate(authorId string, voices []domain.Voice) error
	Updates(limit *uint64, cursor *string) (event.VoicesResponse, error)
	SetStatus(voice *domain.Voice) error
	OwnStatus() *domain.Voice
	Status(userId string) (*domain.Voice, error)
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

func StreamEditVoiceHandler(owner VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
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
		return repo.UpdateVoice(owner.GetOwner().UserId, ev.VoiceId, func(voice *domain.Voice) {
			voice.Speaker = audio.CleanName(ev.Speaker)
			voice.Title = title
			voice.Album = audio.CleanName(ev.Album)
		})
	}
}

func StreamMoveVoiceHandler(owner VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.MoveVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		if err := repo.MoveVoice(owner.GetOwner().UserId, ev.VoiceId, ev.BeforeId); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamDeleteVoiceHandler(owner VoiceOwnerFetcher, repo VoiceStorer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.DeleteVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.VoiceId == "" {
			return nil, ErrEmptyVoiceId
		}
		if err := repo.DeleteVoice(owner.GetOwner().UserId, ev.VoiceId); err != nil {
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

func StreamGetVoicesHandler(info VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		own := info.NodeInfo()
		if warpnet.VerifyAuthorship(s, own.ID.String()) == nil {
			return library.Voices(ev.UserId, ev.Limit, ev.Cursor)
		}
		if ev.UserId != own.OwnerId {
			return event.VoicesResponse{UserId: ev.UserId, Voices: []domain.Voice{}, Cursor: event.EndCursor}, nil
		}
		voices, total, cursor, err := repo.ListReadyVoices(ev.UserId, ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}
		return event.VoicesResponse{UserId: ev.UserId, Voices: voices, Total: total, Cursor: cursor}, nil
	}
}

func StreamGetVoiceHandler(info VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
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
		own := info.NodeInfo()
		if warpnet.VerifyAuthorship(s, own.ID.String()) == nil {
			return library.Voice(ev.UserId, ev.VoiceId)
		}
		if ev.UserId != own.OwnerId {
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

func StreamGetVoiceSoundHandler(info VoiceNodeInformer, repo VoiceStorer, library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceSoundEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.AudioKey == "" {
			return nil, ErrEmptyVoiceAudio
		}
		own := info.NodeInfo()
		if warpnet.VerifyAuthorship(s, own.ID.String()) == nil {
			return library.Sound(ev.UserId, ev.AudioKey, ev.Offset)
		}
		voice, err := repo.FindVoiceByAudio(own.OwnerId, ev.AudioKey)
		if err != nil {
			return nil, err
		}
		if voice.IsCopying {
			return nil, database.ErrVoiceNotFound
		}
		return library.StoredSound(ev.AudioKey, ev.Offset)
	}
}
