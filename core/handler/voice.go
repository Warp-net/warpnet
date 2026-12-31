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
	"math/rand/v2"
	"slices"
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
	maxAskedVoiceNodes = 50
	voiceSearchTimeout = 4 * time.Second
	voiceAnnounceDelay = time.Minute
	voiceChunksPause   = 100 * time.Millisecond
	maxVoiceRestarts   = 8

	ErrEmptyVoiceTitle   warpnet.WarpError = "The voice message needs a title"
	ErrEmptyAlbumTitle   warpnet.WarpError = "The album needs a name"
	ErrLongSearchQuery   warpnet.WarpError = "The search text is too long"
	ErrVoiceOwnerOffline warpnet.WarpError = "The owner of this voice message is offline, please try again later"
	ErrEmptyVoiceId      warpnet.WarpError = "voices: empty voice id"
	ErrEmptyVoiceOwner   warpnet.WarpError = "voices: empty voice owner"
	ErrEmptyVoiceAudio   warpnet.WarpError = "voices: empty audio key"
	ErrWrongVoice        warpnet.WarpError = "voices: another voice in the answer"
	ErrNoVoiceHolders    warpnet.WarpError = "voices: nobody has this audio"
	ErrVoiceNodeBusy     warpnet.WarpError = "voices: the peer asks to slow down"
)

type VoiceStorer interface {
	EditVoice(edited domain.Voice) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	ListReadyVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	MoveVoice(userId, voiceId, beforeId string) error
	DeleteVoice(userId, voiceId string) error
	RenameAlbum(userId, speaker, album, title string) error
	SetWaiting(userId, voiceId string, isWaiting bool) error
	FinishCopying(userId, voiceId string, audio []byte) (domain.Voice, error)
	ListVoiceOwners(audioKey string) (userIds []string, err error)
}

type VoiceLibrary interface {
	Upload(fileName string, data []byte) (voice domain.Voice, isDuplicate bool, err error)
	ListVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error)
	KeepForeignVoices(userId string, cursor *string, page event.VoicesResponse) (event.VoicesResponse, error)
	CheckVoice(userId string, voice domain.Voice) (domain.Voice, error)
	GetStoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error)
	Copy(source domain.Voice) (voice domain.Voice, isDuplicate bool, err error)
	StartCopying(voiceId string) (isStarted bool)
	StopCopying(voiceId string)
	AddUpdate(authorId string, voices []domain.Voice) error
	ListUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error)
	SetStatus(voice *domain.Voice) error
	GetOwnStatus() *domain.Voice
}

type VoiceDownloads interface {
	Read(audioKey string, offset int64) (chunk event.VoiceAudioResponse, isReady bool, err error)
	OrderSources(audioKey string, nodeIds []string) (ordered []string)
	GetNextOffset(audioKey, nodeId string) int64
	Add(audioKey, nodeId string, chunk event.VoiceAudioResponse) error
}

type VoiceSearcher interface {
	SearchLocal(query string) (event.FoundVoicesResponse, error)
	SearchOwn(query string) (event.SearchVoicesResponse, error)
	IsNetworkAsked(query string) bool
	IsAskingAllowed() bool
	AddFound(userId string, voices []domain.Voice)
}

type VoiceOwnerFetcher interface {
	GetOwner() domain.Owner
}

type VoiceUserFetcher interface {
	Get(userId string) (domain.User, error)
	GetByNodeID(nodeId string) (domain.User, error)
}

type VoiceFollowChecker interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type VoiceBlockChecker interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type VoicePeersLister interface {
	Peers() []warpnet.WarpPeerID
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
			go announceVoiceLater(repo, broadcaster, uploaded)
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
	userRepo VoiceUserFetcher,
	downloads VoiceDownloads,
	streamer VoiceStreamer,
	broadcaster VoiceBroadcaster,
) warpnet.WarpHandlerFunc {
	downloader := &voiceDownloader{repo: repo, userRepo: userRepo, downloads: downloads, streamer: streamer}
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.CopyVoiceEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		copied, isDuplicate, err := library.Copy(ev.Voice)
		if err != nil {
			return nil, err
		}
		if copied.IsCopying && library.StartCopying(copied.Id) {
			go copyVoiceAudio(downloader, library, repo, broadcaster, copied)
		}
		return event.CopyVoiceResponse{Voice: copied, IsDuplicate: isDuplicate}, nil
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
		var page event.VoicesResponse
		err = askVoiceNode(streamer, user.NodeId, event.PUBLIC_GET_VOICES, ev, &page)
		if errors.Is(err, ErrVoiceOwnerOffline) {
			stored, err := library.ListVoices(ev.UserId, ev.Limit, ev.Cursor)
			stored.IsOffline = true
			return stored, err
		}
		if err != nil {
			return nil, err
		}
		return library.KeepForeignVoices(ev.UserId, ev.Cursor, page)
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
		var answered domain.Voice
		if err := askVoiceNode(streamer, user.NodeId, event.PUBLIC_GET_VOICE, ev, &answered); err != nil {
			return nil, err
		}
		if answered.Id != ev.VoiceId {
			return nil, ErrWrongVoice
		}
		return library.CheckVoice(ev.UserId, answered)
	}
}

// StreamGetVoiceAudioHandler gives a chunk of an own voice, or passes on one from the nodes that have the audio.
func StreamGetVoiceAudioHandler(
	library VoiceLibrary,
	repo VoiceStorer,
	userRepo VoiceUserFetcher,
	downloads VoiceDownloads,
	streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	downloader := &voiceDownloader{repo: repo, userRepo: userRepo, downloads: downloads, streamer: streamer}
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
		return downloader.getChunk(userId, ev.AudioKey, ev.Offset)
	}
}

// StreamSearchVoicesHandler answers at once with what is known here, or asks the connected nodes first.
func StreamSearchVoicesHandler(
	searcher VoiceSearcher,
	userRepo VoiceUserFetcher,
	followRepo VoiceFollowChecker,
	blockRepo VoiceBlockChecker,
	peers VoicePeersLister,
	streamer VoiceStreamer,
) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.SearchVoicesEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		if len([]rune(ev.Query)) > maxQueryLetters {
			return nil, ErrLongSearchQuery
		}
		if !ev.IsNetwork || !searcher.IsNetworkAsked(ev.Query) {
			return searcher.SearchLocal(ev.Query)
		}
		if !searcher.IsAskingAllowed() {
			found, err := searcher.SearchLocal(ev.Query)
			found.IsLimited = true
			return found, err
		}
		ownerId := streamer.NodeInfo().OwnerId
		users := chooseVoiceUsers(ownerId, peers.Peers(), userRepo, followRepo, blockRepo)
		askUsersForVoices(users, ev.Query, searcher, streamer)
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
		return searcher.SearchOwn(ev.Query)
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
		var status event.VoiceStatusResponse
		err = askVoiceNode(streamer, user.NodeId, event.PUBLIC_GET_VOICE_STATUS, ev, &status)
		if errors.Is(err, ErrVoiceOwnerOffline) {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}
		if err != nil {
			return nil, err
		}
		if status.Voice == nil {
			return event.VoiceStatusResponse{UserId: ev.UserId}, nil
		}
		checked, err := library.CheckVoice(status.Voice.UserId, *status.Voice)
		if err != nil {
			return nil, err
		}
		return event.VoiceStatusResponse{UserId: ev.UserId, Voice: &checked}, nil
	}
}

// voiceDownloader takes an audio from any of the nodes that have it.
type voiceDownloader struct {
	repo      VoiceStorer
	userRepo  VoiceUserFetcher
	downloads VoiceDownloads
	streamer  VoiceStreamer
}

func (d *voiceDownloader) getChunk(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	for {
		chunk, isReady, err := d.downloads.Read(audioKey, offset)
		if err != nil || isReady {
			return chunk, err
		}
		if err := d.downloadNext(userId, audioKey); err != nil {
			return event.VoiceAudioResponse{}, err
		}
	}
}

func (d *voiceDownloader) downloadNext(userId, audioKey string) error {
	nodeIds, lastErr := d.listHolders(userId, audioKey)
	for _, nodeId := range d.downloads.OrderSources(audioKey, nodeIds) {
		request := event.GetVoiceAudioEvent{
			UserId: userId, AudioKey: audioKey, Offset: d.downloads.GetNextOffset(audioKey, nodeId),
		}
		var chunk event.VoiceAudioResponse
		err := askVoiceNode(d.streamer, nodeId, event.PUBLIC_GET_VOICE_AUDIO, request, &chunk)
		if err == nil {
			err = d.downloads.Add(audioKey, nodeId, chunk)
		}
		if err == nil || errors.Is(err, voice.ErrReplaced) {
			return err
		}
		log.Debugf("voices: a chunk of an audio from %s: %v", nodeId, err)
		if !errors.Is(lastErr, ErrVoiceNodeBusy) {
			lastErr = err
		}
	}
	if lastErr == nil {
		return ErrNoVoiceHolders
	}
	return lastErr
}

func (d *voiceDownloader) listHolders(userId, audioKey string) (nodeIds []string, err error) {
	userIds, err := d.repo.ListVoiceOwners(audioKey)
	if err != nil {
		return nil, err
	}
	ownNodeId := d.streamer.NodeInfo().ID.String()
	for _, id := range append([]string{userId}, userIds...) {
		user, userErr := d.userRepo.Get(id)
		if userErr != nil {
			err = userErr
			continue
		}
		if user.NodeId != ownNodeId {
			nodeIds = append(nodeIds, user.NodeId)
		}
	}
	return nodeIds, err
}

// getWhole downloads all of the audio, as long as its voice is not deleted.
func (d *voiceDownloader) getWhole(copied domain.Voice) (data []byte, err error) {
	restartsCount := 0
	for {
		current, err := d.repo.GetVoice(copied.UserId, copied.Id)
		if err != nil {
			return nil, err
		}
		chunk, err := d.getChunk(copied.SourceUserId, copied.AudioKey, int64(len(data)))
		if errors.Is(err, voice.ErrReplaced) && restartsCount < maxVoiceRestarts {
			restartsCount++
			data = nil
			continue
		}
		if err != nil {
			return nil, err
		}
		if current.IsWaiting {
			if err := d.repo.SetWaiting(copied.UserId, copied.Id, false); err != nil {
				return nil, err
			}
		}
		data = append(data, chunk.Data...)
		if int64(len(data)) >= chunk.Size {
			return data, nil
		}
		time.Sleep(voiceChunksPause)
	}
}

func copyVoiceAudio(
	downloader *voiceDownloader, library VoiceLibrary, repo VoiceStorer, broadcaster VoiceBroadcaster, copied domain.Voice,
) {
	defer library.StopCopying(copied.Id)

	data, err := downloader.getWhole(copied)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return
	}
	if err != nil {
		log.Warnf("voices: copying %s from %s: %v", copied.Id, copied.SourceUserId, err)
		if err := repo.SetWaiting(copied.UserId, copied.Id, true); err != nil {
			log.Errorf("voices: marking %s as waiting: %v", copied.Id, err)
		}
		return
	}
	finished, err := repo.FinishCopying(copied.UserId, copied.Id, data)
	if err != nil {
		log.Errorf("voices: storing a copy of %s: %v", copied.Id, err)
		return
	}
	go announceVoiceLater(repo, broadcaster, finished)
}

// announceVoiceLater gives the owner time to correct the names or to change their mind.
func announceVoiceLater(repo VoiceStorer, broadcaster VoiceBroadcaster, added domain.Voice) {
	time.Sleep(voiceAnnounceDelay)
	announceVoice(repo, broadcaster, added)
}

func announceVoice(repo VoiceStorer, broadcaster VoiceBroadcaster, added domain.Voice) {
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

// chooseVoiceUsers returns the users whose nodes are connected now, the followed ones first.
func chooseVoiceUsers(
	ownerId string,
	peerIds []warpnet.WarpPeerID,
	userRepo VoiceUserFetcher,
	followRepo VoiceFollowChecker,
	blockRepo VoiceBlockChecker,
) []domain.User {
	var followed, others []domain.User
	for _, peerId := range peerIds {
		user, err := userRepo.GetByNodeID(peerId.String())
		if err != nil || user.Id == ownerId {
			continue // a relay or a moderator has no user
		}
		isBlocked, err := blockRepo.IsBlocked(ownerId, user.Id)
		if err != nil {
			log.Warnf("voices: is %s blocked: %v", user.Id, err)
		}
		if isBlocked {
			continue
		}
		if followRepo.IsFollowing(ownerId, user.Id) {
			followed = append(followed, user)
			continue
		}
		others = append(others, user)
	}
	rand.Shuffle(len(followed), func(i, j int) { followed[i], followed[j] = followed[j], followed[i] }) //nolint:gosec
	rand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })           //nolint:gosec
	users := slices.Concat(followed, others)
	return users[:min(len(users), maxAskedVoiceNodes)]
}

type voicesAnswer struct {
	userId string
	voices []domain.Voice
}

// askUsersForVoices asks all the nodes at once and takes what comes in time.
func askUsersForVoices(users []domain.User, query string, searcher VoiceSearcher, streamer VoiceStreamer) {
	answers := make(chan voicesAnswer, len(users))
	for _, user := range users {
		go askUserForVoices(user, query, streamer, answers)
	}
	timeout := time.After(voiceSearchTimeout)
	for range users {
		select {
		case answer := <-answers:
			searcher.AddFound(answer.userId, answer.voices)
		case <-timeout:
			return
		}
	}
}

func askUserForVoices(user domain.User, query string, streamer VoiceStreamer, answers chan<- voicesAnswer) {
	var found event.SearchVoicesResponse
	request := event.SearchVoicesEvent{Query: query}
	if err := askVoiceNode(streamer, user.NodeId, event.PUBLIC_GET_VOICE_SEARCH, request, &found); err != nil {
		log.Debugf("voices: searching at %s: %v", user.NodeId, err)
	}
	answers <- voicesAnswer{userId: user.Id, voices: found.Voices}
}

func askVoiceNode(streamer VoiceStreamer, nodeId string, path stream.WarpRoute, request, response any) error {
	bt, err := streamer.GenericStream(nodeId, path, request)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return ErrVoiceOwnerOffline
	}
	if err != nil {
		return err
	}
	if stream.IsRateLimited(bt) {
		return ErrVoiceNodeBusy
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(bt, &possibleError); possibleError.Message != "" {
		return possibleError
	}
	return json.Unmarshal(bt, response)
}
