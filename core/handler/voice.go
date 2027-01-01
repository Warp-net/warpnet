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
	"errors"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/voice"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	maxQueryLetters    = 200
	maxTweetVoices     = 10
	voiceSearchTimeout = 4 * time.Second
	voiceAnnounceDelay = time.Minute
	voiceChunksPause   = 100 * time.Millisecond

	ErrEmptyVoiceTitle warpnet.WarpError = "voices: empty title"
	ErrEmptyAlbumTitle warpnet.WarpError = "voices: empty album name"
	ErrLongSearchQuery warpnet.WarpError = "voices: search query is too long"
	ErrTooManyVoices   warpnet.WarpError = "voices: too many attached: 10 is the maximum"
	ErrSponsoredVoices warpnet.WarpError = "voices: not allowed in a sponsored tweet"
	ErrQuoteVoices     warpnet.WarpError = "voices: not allowed in a quote"
	ErrForeignVoice    warpnet.WarpError = "voices: attached voice belongs to another user"
	ErrUnfinishedVoice warpnet.WarpError = "voices: attached voice is still being copied"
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
	KeepForeignVoices(userId string, cursor *string, answer []byte) (event.VoicesResponse, error)
	ReadForeignVoice(userId, voiceId string, answer []byte) (domain.Voice, error)
	ReadForeignStatus(userId string, answer []byte) (event.VoiceStatusResponse, error)
	GetStoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	Copy(source domain.Voice) (voice domain.Voice, isDuplicate bool, err error)
	StartCopying(voiceId string) (isStarted bool)
	FinishCopying(copied domain.Voice) (isFinished bool, err error)
	StopCopying(copied domain.Voice, reason error)
	AddUpdate(authorId string, voices []domain.Voice) error
	ListUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error)
	SetStatus(voice *domain.Voice) error
	GetOwnStatus() *domain.Voice
	ReadAudio(audioKey string, offset int64) (chunk event.VoiceAudioResponse, isReady bool, err error)
	ChooseSource(userId, audioKey string) (nodeId string, request event.GetVoiceAudioEvent, err error)
	SkipSource(nodeId, audioKey string, reason error)
	AddChunk(nodeId string, request event.GetVoiceAudioEvent, answer []byte) error
	SearchLocal(query string) (event.FoundVoicesResponse, error)
	SearchOwn(query string) (event.SearchVoicesResponse, error)
	ChooseUsers(query string) (users []domain.User, isLimited bool)
	AddFound(userId string, answer []byte)
}

type VoiceOwnerFetcher interface {
	GetOwner() domain.Owner
}

type VoiceUserFetcher interface {
	Get(userId string) (domain.User, error)
}

type VoiceStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type VoiceBroadcaster interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) (err error)
}

func StreamUploadVoiceHandler(library VoiceLibrary, repo VoiceStorer, broadcaster VoiceBroadcaster) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.UploadVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		uploaded, isDuplicate, err := library.Upload(ev.FileName, ev.Data)
		if err != nil {
			return nil, err
		}
		if !isDuplicate {
			go announceVoice(repo, broadcaster, uploaded)
		}
		return event.UploadVoiceResponse{Voice: uploaded, IsDuplicate: isDuplicate}, nil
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

// StreamCopyVoiceHandler adds a voice of another user to the own ones. The clients repeat the call
// until the copy is ready, so every call goes on with the download if it has stopped.
func StreamCopyVoiceHandler(
	library VoiceLibrary,
	repo VoiceStorer,
	streamer VoiceStreamer,
	broadcaster VoiceBroadcaster,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.CopyVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		copied, isDuplicate, err := library.Copy(ev.Voice)
		if err != nil {
			return nil, err
		}
		response := event.CopyVoiceResponse{Voice: copied, IsDuplicate: isDuplicate}
		if !copied.IsCopying || !library.StartCopying(copied.Id) {
			return response, nil
		}
		go func() {
			isFinished, err := library.FinishCopying(copied)
			for err == nil && !isFinished {
				err = requestVoiceAudio(library, streamer, copied.SourceUserId, copied.AudioKey)
				if err == nil || errors.Is(err, voice.ErrReplaced) {
					time.Sleep(voiceChunksPause)
					isFinished, err = library.FinishCopying(copied)
				}
			}
			library.StopCopying(copied, err)
			if isFinished {
				announceVoice(repo, broadcaster, copied)
			}
		}()
		return response, nil
	}
}

func StreamGetVoicesHandler(
	library VoiceLibrary, repo VoiceStorer, userRepo VoiceUserFetcher, streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		ownNodeInfo := streamer.NodeInfo()
		isOwner := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if isOwner && ev.UserId == ownNodeInfo.OwnerId {
			return library.ListVoices(ev.UserId, ev.Limit, ev.Cursor)
		}
		if !isOwner && ev.UserId != ownNodeInfo.OwnerId {
			return event.VoicesResponse{UserId: ev.UserId, Voices: []domain.Voice{}, Cursor: event.EndCursor}, nil
		}
		if !isOwner {
			voices, total, cursor, err := repo.ListReadyVoices(ev.UserId, ev.Limit, ev.Cursor)
			if err != nil {
				return nil, err
			}
			return event.VoicesResponse{UserId: ev.UserId, Voices: voices, Total: total, Cursor: cursor}, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		answer, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICES, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			stored, err := library.ListVoices(ev.UserId, ev.Limit, ev.Cursor)
			stored.IsOffline = true
			return stored, err
		}
		if err != nil {
			return nil, err
		}
		return library.KeepForeignVoices(ev.UserId, ev.Cursor, answer)
	}
}

func StreamGetVoiceHandler(
	library VoiceLibrary, repo VoiceStorer, userRepo VoiceUserFetcher, streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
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
		ownNodeInfo := streamer.NodeInfo()
		isOwner := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if ev.UserId == ownNodeInfo.OwnerId {
			own, err := repo.GetVoice(ev.UserId, ev.VoiceId)
			if err != nil {
				return nil, err
			}
			if own.IsCopying && !isOwner {
				return nil, database.ErrVoiceNotFound
			}
			return own, nil
		}
		if !isOwner {
			return nil, database.ErrVoiceNotFound
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		answer, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return nil, voice.ErrOwnerOffline
		}
		if err != nil {
			return nil, err
		}
		return library.ReadForeignVoice(ev.UserId, ev.VoiceId, answer)
	}
}

// StreamGetVoiceAudioHandler gives a chunk of an own voice, or passes on one from the nodes that have the audio.
func StreamGetVoiceAudioHandler(
	library VoiceLibrary, repo VoiceStorer, streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceAudioEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.AudioKey == "" {
			return nil, ErrEmptyVoiceAudio
		}
		ownNodeInfo := streamer.NodeInfo()
		own, err := repo.FindVoiceByAudio(ownNodeInfo.OwnerId, ev.AudioKey)
		if err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
			return nil, err
		}
		if err == nil && !own.IsCopying {
			return library.GetStoredAudio(ev.AudioKey, ev.Offset)
		}
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) != nil {
			return nil, database.ErrVoiceNotFound
		}
		userId := ev.UserId
		if userId == ownNodeInfo.OwnerId {
			userId = own.SourceUserId
		}
		for {
			chunk, isReady, err := library.ReadAudio(ev.AudioKey, ev.Offset)
			if err != nil {
				return nil, err
			}
			if isReady {
				return chunk, nil
			}
			if err := requestVoiceAudio(library, streamer, userId, ev.AudioKey); err != nil {
				return nil, err
			}
		}
	}
}

// StreamSearchVoicesHandler answers at once with what is known here, or asks the connected nodes first.
func StreamSearchVoicesHandler(library VoiceLibrary, streamer VoiceStreamer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		if !ev.IsNetwork {
			return library.SearchLocal(ev.Query)
		}

		users, isLimited := library.ChooseUsers(ev.Query)
		answered := make(chan struct{}, len(users))
		for _, user := range users {
			go func() {
				defer func() { answered <- struct{}{} }()
				request := event.SearchVoicesEvent{Query: ev.Query}
				answer, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE_SEARCH, request)
				if err != nil {
					log.Debugf("voices: searching at %s: %v", user.NodeId, err)
					return
				}
				library.AddFound(user.Id, answer)
			}()
		}
		timeout := time.After(voiceSearchTimeout)
		for range users {
			select {
			case <-answered:
				continue
			case <-timeout:
			}
			break
		}
		found, err := library.SearchLocal(ev.Query)
		found.IsLimited = isLimited
		return found, err
	}
}

func StreamSearchOwnVoicesHandler(library VoiceLibrary) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		return library.SearchOwn(ev.Query)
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

func StreamGetVoiceStatusHandler(
	library VoiceLibrary, userRepo VoiceUserFetcher, streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceStatusEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, ErrEmptyVoiceOwner
		}
		ownNodeInfo := streamer.NodeInfo()
		if ev.UserId == ownNodeInfo.OwnerId {
			return event.VoiceStatusResponse{UserId: ev.UserId, Voice: library.GetOwnStatus()}, nil
		}
		isOwner := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if !isOwner {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		answer, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE_STATUS, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}
		if err != nil {
			return nil, err
		}
		return library.ReadForeignStatus(ev.UserId, answer)
	}
}

func validateVoices(tweet domain.Tweet) error {
	if len(tweet.Voices) == 0 {
		return nil
	}
	if tweet.IsSponsored() {
		return ErrSponsoredVoices
	}
	if tweet.QuotedTweetId != nil && *tweet.QuotedTweetId != "" {
		return ErrQuoteVoices
	}
	if len(tweet.Voices) > maxTweetVoices {
		return ErrTooManyVoices
	}
	for _, attached := range tweet.Voices {
		if attached.UserId != tweet.UserId {
			return ErrForeignVoice
		}
		if attached.IsCopying {
			return ErrUnfinishedVoice
		}
		if err := voice.Validate(attached); err != nil {
			return err
		}
	}
	return nil
}

// requestVoiceAudio asks one of the nodes that have the audio for its next chunk.
func requestVoiceAudio(library VoiceLibrary, streamer VoiceStreamer, userId, audioKey string) error {
	nodeId, request, err := library.ChooseSource(userId, audioKey)
	if err != nil {
		return err
	}
	answer, err := streamer.GenericStream(nodeId, event.PUBLIC_GET_VOICE_AUDIO, request)
	if err != nil {
		library.SkipSource(nodeId, audioKey, err)
		return nil
	}
	return library.AddChunk(nodeId, request, answer)
}

// announceVoice gives the owner time to correct the names or to change their mind before the followers learn.
func announceVoice(repo VoiceStorer, broadcaster VoiceBroadcaster, added domain.Voice) {
	time.Sleep(voiceAnnounceDelay)
	current, err := repo.GetVoice(added.UserId, added.Id)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return
	}
	if err != nil {
		log.Errorf("voices: announcing %s: %v", added.Id, err)
		return
	}
	bt, err := json.Marshal(event.VoiceUpdateEvent{UserId: current.UserId, Voices: []domain.Voice{current}})
	if err != nil {
		log.Errorf("voices: announcing %s: %v", added.Id, err)
		return
	}
	if err := broadcaster.PublishUpdateToFollowers(current.UserId, event.PUBLIC_POST_VOICE_UPDATE, bt); err != nil {
		log.Errorf("voices: announcing %s: %v", added.Id, err)
	}
}
