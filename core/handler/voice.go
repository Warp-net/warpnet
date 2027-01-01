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
	voiceSearchTimeout = 4 * time.Second
	voiceAnnounceDelay = time.Minute
	voiceChunksPause   = 100 * time.Millisecond

	ErrEmptyVoiceTitle warpnet.WarpError = "voices: empty title"
	ErrEmptyAlbumTitle warpnet.WarpError = "voices: empty album name"
	ErrLongSearchQuery warpnet.WarpError = "voices: search query is too long"
	ErrEmptyVoiceId    warpnet.WarpError = "voices: empty voice id"
	ErrEmptyVoiceOwner warpnet.WarpError = "voices: empty voice owner"
	ErrEmptyVoiceAudio warpnet.WarpError = "voices: empty audio key"
)

type VoiceEditor interface {
	EditVoice(edited domain.Voice) (domain.Voice, error)
	MoveVoice(userId, voiceId, beforeId string) error
	DeleteVoice(userId, voiceId string) error
}

type VoiceAlbumEditor interface {
	RenameAlbum(userId, speaker, album, title string) error
}

type ReadyVoiceGetter interface {
	GetReadyVoice(voiceId string) (domain.Voice, error)
}

type VoiceUploader interface {
	ReadyVoiceGetter
	Upload(fileName string, data []byte) (event.UploadVoiceResponse, error)
}

type VoiceAudioReceiver interface {
	AddResponse(request voice.AudioRequest, resp []byte) (isWhole bool, err error)
	FailRequest(request voice.AudioRequest, reason error)
}

type VoiceCopyDownloader interface {
	ReadyVoiceGetter
	VoiceAudioReceiver
	NextCopyRequest(voiceId string) (voice.AudioRequest, error)
}

type VoiceCopier interface {
	VoiceCopyDownloader
	Copy(source domain.Voice) (event.CopyVoiceResponse, error)
}

type VoicesLister interface {
	VoiceCopyDownloader
	ListOwnVoices(limit *uint64, cursor *string) (event.VoicesResponse, error)
	ListReadyVoices(limit *uint64, cursor *string) (event.VoicesResponse, error)
	ListUnfinished(voices []domain.Voice) []domain.Voice
	ListOthersVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	ReadVoicesPage(userId string, cursor *string, resp []byte) (event.VoicesResponse, error)
}

type VoiceReader interface {
	ReadyVoiceGetter
	GetOwnVoice(voiceId string) (domain.Voice, error)
	ReadVoice(userId, voiceId string, resp []byte) (domain.Voice, error)
}

type VoiceAudioReader interface {
	VoiceAudioReceiver
	NextRequest(userId, audioKey string) (voice.AudioRequest, error)
	ReadOwnAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	ReadAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
}

type VoiceSearcher interface {
	ChooseSearchPeers(query string) ([]domain.User, error)
	AddFound(userId string, resp []byte)
	SearchKnown(query string) (event.FoundVoicesResponse, error)
}

type OwnVoiceSearcher interface {
	SearchOwn(query string) (event.SearchVoicesResponse, error)
}

type VoiceUpdatesKeeper interface {
	AddVoiceUpdates(authorId string, voices []domain.Voice) error
	ListVoiceUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error)
}

type VoiceStatusKeeper interface {
	SetStatus(voice *domain.Voice) error
	GetStatus() *domain.Voice
	ReadStatus(userId string, resp []byte) (event.VoiceStatusResponse, error)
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

func StreamUploadVoiceHandler(voices VoiceUploader, broadcaster VoiceBroadcaster) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.UploadVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		uploaded, err := voices.Upload(ev.FileName, ev.Data)
		if err != nil {
			return nil, err
		}
		if !uploaded.IsDuplicate {
			go announceVoice(voices, broadcaster, uploaded.Voice)
		}
		return uploaded, nil
	}
}

func StreamEditVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceEditor) warpnet.WarpHandlerFunc {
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

func StreamMoveVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceEditor) warpnet.WarpHandlerFunc {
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

func StreamDeleteVoiceHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceEditor) warpnet.WarpHandlerFunc {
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

// StreamCopyVoiceHandler adds a voice of another user to the own ones.
func StreamCopyVoiceHandler(
	voices VoiceCopier, streamer VoiceStreamer, broadcaster VoiceBroadcaster,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.CopyVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		copied, err := voices.Copy(ev.Voice)
		if err != nil {
			return nil, err
		}
		go downloadCopy(voices, streamer, broadcaster, copied.Voice)
		return copied, nil
	}
}

func StreamGetVoicesHandler(
	voices VoicesLister, userRepo VoiceUserFetcher, streamer VoiceStreamer, broadcaster VoiceBroadcaster,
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
		if !isOwner && ev.UserId != ownNodeInfo.OwnerId {
			return event.VoicesResponse{UserId: ev.UserId, Voices: []domain.Voice{}, Cursor: event.EndCursor}, nil
		}
		if !isOwner {
			return voices.ListReadyVoices(ev.Limit, ev.Cursor)
		}
		if ev.UserId == ownNodeInfo.OwnerId {
			own, err := voices.ListOwnVoices(ev.Limit, ev.Cursor)
			if err != nil {
				return nil, err
			}
			for _, copied := range voices.ListUnfinished(own.Voices) {
				go downloadCopy(voices, streamer, broadcaster, copied)
			}
			return own, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICES, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			stored, err := voices.ListOthersVoices(ev.UserId, ev.Limit, ev.Cursor)
			stored.IsOffline = true
			return stored, err
		}
		if err != nil {
			return nil, err
		}
		return voices.ReadVoicesPage(ev.UserId, ev.Cursor, resp)
	}
}

func StreamGetVoiceHandler(voices VoiceReader, userRepo VoiceUserFetcher, streamer VoiceStreamer) warpnet.WarpHandlerFunc {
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
		if !isOwner && ev.UserId != ownNodeInfo.OwnerId {
			return nil, database.ErrVoiceNotFound
		}
		if !isOwner {
			return voices.GetReadyVoice(ev.VoiceId)
		}
		if ev.UserId == ownNodeInfo.OwnerId {
			return voices.GetOwnVoice(ev.VoiceId)
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return nil, voice.ErrOwnerOffline
		}
		if err != nil {
			return nil, err
		}
		return voices.ReadVoice(ev.UserId, ev.VoiceId, resp)
	}
}

// StreamGetVoiceAudioHandler gives a chunk of an own voice, or passes on one from the nodes that have the audio.
func StreamGetVoiceAudioHandler(voices VoiceAudioReader, streamer VoiceStreamer) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceAudioEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if ev.AudioKey == "" {
			return nil, ErrEmptyVoiceAudio
		}
		ownNodeInfo := streamer.NodeInfo()
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) != nil {
			return voices.ReadOwnAudio(ev.AudioKey, ev.Offset)
		}
		for {
			chunk, err := voices.ReadAudio(ev.AudioKey, ev.Offset)
			if !errors.Is(err, voice.ErrNotDownloaded) {
				return chunk, err
			}
			request, err := voices.NextRequest(ev.UserId, ev.AudioKey)
			if err != nil {
				return nil, err
			}
			if _, err := requestVoiceAudio(voices, streamer, request); err != nil {
				return nil, err
			}
		}
	}
}

// StreamSearchVoicesHandler responds at once with what is known here, or asks the connected nodes first.
func StreamSearchVoicesHandler(voices VoiceSearcher, streamer VoiceStreamer) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		if !ev.IsNetwork {
			return voices.SearchKnown(ev.Query)
		}

		users, chooseErr := voices.ChooseSearchPeers(ev.Query)
		done := make(chan struct{}, len(users))
		for _, user := range users {
			go func() {
				defer func() { done <- struct{}{} }()
				request := event.SearchVoicesEvent{Query: ev.Query}
				resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE_SEARCH, request)
				if err != nil {
					log.Debugf("voices: searching at %s: %v", user.NodeId, err)
					return
				}
				voices.AddFound(user.Id, resp)
			}()
		}
		timeout := time.After(voiceSearchTimeout)
		for range users {
			select {
			case <-done:
				continue
			case <-timeout:
			}
			break
		}
		found, err := voices.SearchKnown(ev.Query)
		found.IsLimited = errors.Is(chooseErr, voice.ErrTooManySearches)
		return found, err
	}
}

func StreamSearchOwnVoicesHandler(voices OwnVoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		return voices.SearchOwn(ev.Query)
	}
}

func StreamRenameAlbumHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceAlbumEditor) warpnet.WarpHandlerFunc {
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

func StreamDeleteAlbumHandler(ownerFetcher VoiceOwnerFetcher, repo VoiceAlbumEditor) warpnet.WarpHandlerFunc {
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

func StreamVoiceUpdateHandler(voices VoiceUpdatesKeeper, userRepo VoiceUserFetcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.VoiceUpdateEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		author, _ := userRepo.Get(ev.UserId)
		if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
			return nil, err
		}
		if err := voices.AddVoiceUpdates(ev.UserId, ev.Voices); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceUpdatesHandler(voices VoiceUpdatesKeeper) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceUpdatesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		return voices.ListVoiceUpdates(ev.Limit, ev.Cursor)
	}
}

func StreamSetVoiceStatusHandler(voices VoiceStatusKeeper) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SetVoiceStatusEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if err := voices.SetStatus(ev.Voice); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceStatusHandler(
	voices VoiceStatusKeeper, userRepo VoiceUserFetcher, streamer VoiceStreamer,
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
			return event.VoiceStatusResponse{UserId: ev.UserId, Voice: voices.GetStatus()}, nil
		}
		isOwner := warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) == nil
		if !isOwner {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICE_STATUS, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}
		if err != nil {
			return nil, err
		}
		return voices.ReadStatus(ev.UserId, resp)
	}
}

// downloadCopy goes on until the copy is ready or nobody can give its audio now. The clients repeat the
// requests that start it while they show an unfinished copy.
func downloadCopy(
	voices VoiceCopyDownloader, streamer VoiceStreamer, broadcaster VoiceBroadcaster, copied domain.Voice,
) {
	for {
		request, err := voices.NextCopyRequest(copied.Id)
		if err != nil {
			log.Debugf("voices: nothing to ask for %s: %v", copied.Id, err)
			return
		}
		isWhole, err := requestVoiceAudio(voices, streamer, request)
		if err != nil {
			log.Warnf("voices: copying %s: %v", copied.Id, err)
			return
		}
		if isWhole {
			announceVoice(voices, broadcaster, copied)
			return
		}
		time.Sleep(voiceChunksPause)
	}
}

// requestVoiceAudio asks the chosen node for a chunk of an audio.
func requestVoiceAudio(
	voices VoiceAudioReceiver, streamer VoiceStreamer, request voice.AudioRequest,
) (isWhole bool, err error) {
	resp, err := streamer.GenericStream(request.NodeId, event.PUBLIC_GET_VOICE_AUDIO, request.Event)
	if err != nil {
		voices.FailRequest(request, err)
		return false, nil
	}
	return voices.AddResponse(request, resp)
}

// announceVoice gives the owner time to correct the names or to change their mind before the followers learn.
func announceVoice(voices ReadyVoiceGetter, broadcaster VoiceBroadcaster, added domain.Voice) {
	time.Sleep(voiceAnnounceDelay)
	current, err := voices.GetReadyVoice(added.Id)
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
