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

type VoiceGetter interface {
	GetVoice(userId, voiceId string) (domain.Voice, error)
}

type OwnVoicesLister interface {
	List(limit *uint64, cursor *string) (event.VoicesResponse, error)
	ListReady(limit *uint64, cursor *string) (event.VoicesResponse, error)
}

type VoiceUploader interface {
	Upload(fileName string, data []byte) (event.UploadVoiceResponse, error)
}

type VoiceCopier interface {
	Copy(source domain.Voice) (event.CopyVoiceResponse, error)
}

type OwnVoiceGetter interface {
	GetVoice(voiceId string) (domain.Voice, error)
	GetReadyVoice(voiceId string) (domain.Voice, error)
}

type VoiceAudioReader interface {
	ReadOwn(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	Read(audioKey string, offset int64) (event.VoiceAudioResponse, error)
}

type VoiceAudioReceiver interface {
	AddResponse(request voice.AudioRequest, resp []byte) (isWhole bool, err error)
	Fail(request voice.AudioRequest, reason error)
}

type VoiceDownloader interface {
	VoiceAudioReceiver
	NextRequest(userId, audioKey string) (voice.AudioRequest, error)
}

type VoiceCopyDownloader interface {
	VoiceAudioReceiver
	ListUnfinished(voices []domain.Voice) []domain.Voice
	NextRequest(voiceId string) (voice.AudioRequest, error)
}

type ForeignVoicesReader interface {
	List(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	ReadPage(userId string, cursor *string, resp []byte) (event.VoicesResponse, error)
}

type ForeignVoiceReader interface {
	ReadVoice(userId, voiceId string, resp []byte) (domain.Voice, error)
}

type ForeignStatusReader interface {
	ReadStatus(userId string, resp []byte) (event.VoiceStatusResponse, error)
}

type VoiceSearcher interface {
	SearchKnown(query string) (event.FoundVoicesResponse, error)
	AddFound(userId string, resp []byte)
}

type OwnVoiceSearcher interface {
	SearchOwn(query string) (event.SearchVoicesResponse, error)
}

type VoiceSearchPeers interface {
	Choose(query string) ([]domain.User, error)
}

type VoiceUpdatesKeeper interface {
	Add(authorId string, voices []domain.Voice) error
	List(limit *uint64, cursor *string) (event.VoicesResponse, error)
}

type VoiceStatusKeeper interface {
	Set(voice *domain.Voice) error
	Get() *domain.Voice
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

func StreamUploadVoiceHandler(library VoiceUploader, repo VoiceGetter, broadcaster VoiceBroadcaster) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.UploadVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		uploaded, err := library.Upload(ev.FileName, ev.Data)
		if err != nil {
			return nil, err
		}
		if !uploaded.IsDuplicate {
			go announceVoice(repo, broadcaster, uploaded.Voice)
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
	library VoiceCopier,
	copies VoiceCopyDownloader,
	repo VoiceGetter,
	streamer VoiceStreamer,
	broadcaster VoiceBroadcaster,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.CopyVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		copied, err := library.Copy(ev.Voice)
		if err != nil {
			return nil, err
		}
		go downloadCopy(copies, repo, streamer, broadcaster, copied.Voice)
		return copied, nil
	}
}

func StreamGetVoicesHandler(
	library OwnVoicesLister,
	copies VoiceCopyDownloader,
	foreign ForeignVoicesReader,
	repo VoiceGetter,
	userRepo VoiceUserFetcher,
	streamer VoiceStreamer,
	broadcaster VoiceBroadcaster,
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
			return library.ListReady(ev.Limit, ev.Cursor)
		}
		if ev.UserId == ownNodeInfo.OwnerId {
			own, err := library.List(ev.Limit, ev.Cursor)
			if err != nil {
				return nil, err
			}
			for _, copied := range copies.ListUnfinished(own.Voices) {
				go downloadCopy(copies, repo, streamer, broadcaster, copied)
			}
			return own, nil
		}

		user, err := userRepo.Get(ev.UserId)
		if err != nil {
			return nil, err
		}
		resp, err := streamer.GenericStream(user.NodeId, event.PUBLIC_GET_VOICES, ev)
		if errors.Is(err, warpnet.ErrNodeIsOffline) {
			stored, err := foreign.List(ev.UserId, ev.Limit, ev.Cursor)
			stored.IsOffline = true
			return stored, err
		}
		if err != nil {
			return nil, err
		}
		return foreign.ReadPage(ev.UserId, ev.Cursor, resp)
	}
}

func StreamGetVoiceHandler(
	library OwnVoiceGetter,
	foreign ForeignVoiceReader,
	userRepo VoiceUserFetcher,
	streamer VoiceStreamer,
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
		if !isOwner && ev.UserId != ownNodeInfo.OwnerId {
			return nil, database.ErrVoiceNotFound
		}
		if !isOwner {
			return library.GetReadyVoice(ev.VoiceId)
		}
		if ev.UserId == ownNodeInfo.OwnerId {
			return library.GetVoice(ev.VoiceId)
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
		return foreign.ReadVoice(ev.UserId, ev.VoiceId, resp)
	}
}

// StreamGetVoiceAudioHandler gives a chunk of an own voice, or passes on one from the nodes that have the audio.
func StreamGetVoiceAudioHandler(
	reader VoiceAudioReader, downloads VoiceDownloader, streamer VoiceStreamer,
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
		if warpnet.VerifyAuthorship(s, ownNodeInfo.ID.String()) != nil {
			return reader.ReadOwn(ev.AudioKey, ev.Offset)
		}
		for {
			chunk, err := reader.Read(ev.AudioKey, ev.Offset)
			if !errors.Is(err, voice.ErrNotDownloaded) {
				return chunk, err
			}
			request, err := downloads.NextRequest(ev.UserId, ev.AudioKey)
			if err != nil {
				return nil, err
			}
			if _, err := requestVoiceAudio(downloads, streamer, request); err != nil {
				return nil, err
			}
		}
	}
}

// StreamSearchVoicesHandler responds at once with what is known here, or asks the connected nodes first.
func StreamSearchVoicesHandler(
	searcher VoiceSearcher, peers VoiceSearchPeers, streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		if !ev.IsNetwork {
			return searcher.SearchKnown(ev.Query)
		}

		users, chooseErr := peers.Choose(ev.Query)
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
				searcher.AddFound(user.Id, resp)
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
		found, err := searcher.SearchKnown(ev.Query)
		found.IsLimited = errors.Is(chooseErr, voice.ErrTooManySearches)
		return found, err
	}
}

func StreamSearchOwnVoicesHandler(searcher OwnVoiceSearcher) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		return searcher.SearchOwn(ev.Query)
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

func StreamVoiceUpdateHandler(userRepo VoiceUserFetcher, updates VoiceUpdatesKeeper) warpnet.WarpHandlerFunc {
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		var ev event.VoiceUpdateEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		author, _ := userRepo.Get(ev.UserId)
		if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
			return nil, err
		}
		if err := updates.Add(ev.UserId, ev.Voices); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceUpdatesHandler(updates VoiceUpdatesKeeper) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetVoiceUpdatesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		return updates.List(ev.Limit, ev.Cursor)
	}
}

func StreamSetVoiceStatusHandler(status VoiceStatusKeeper) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SetVoiceStatusEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if err := status.Set(ev.Voice); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

func StreamGetVoiceStatusHandler(
	status VoiceStatusKeeper, foreign ForeignStatusReader, userRepo VoiceUserFetcher, streamer VoiceStreamer,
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
			return event.VoiceStatusResponse{UserId: ev.UserId, Voice: status.Get()}, nil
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
		return foreign.ReadStatus(ev.UserId, resp)
	}
}

// downloadCopy goes on until the copy is ready or nobody can give its audio now. The clients repeat the
// requests that start it while they show an unfinished copy.
func downloadCopy(
	copies VoiceCopyDownloader, repo VoiceGetter, streamer VoiceStreamer, broadcaster VoiceBroadcaster, copied domain.Voice,
) {
	for {
		request, err := copies.NextRequest(copied.Id)
		if err != nil {
			log.Debugf("voices: nothing to ask for %s: %v", copied.Id, err)
			return
		}
		isWhole, err := requestVoiceAudio(copies, streamer, request)
		if err != nil {
			log.Warnf("voices: copying %s: %v", copied.Id, err)
			return
		}
		if isWhole {
			announceVoice(repo, broadcaster, copied)
			return
		}
		time.Sleep(voiceChunksPause)
	}
}

// requestVoiceAudio asks the chosen node for a chunk of an audio.
func requestVoiceAudio(
	receiver VoiceAudioReceiver, streamer VoiceStreamer, request voice.AudioRequest,
) (isWhole bool, err error) {
	resp, err := streamer.GenericStream(request.NodeId, event.PUBLIC_GET_VOICE_AUDIO, request.Event)
	if err != nil {
		receiver.Fail(request, err)
		return false, nil
	}
	return receiver.AddResponse(request, resp)
}

// announceVoice gives the owner time to correct the names or to change their mind before the followers learn.
func announceVoice(repo VoiceGetter, broadcaster VoiceBroadcaster, added domain.Voice) {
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
