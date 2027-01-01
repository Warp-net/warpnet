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

package voice

import (
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/hashicorp/golang-lru/v2/expirable"
	log "github.com/sirupsen/logrus"
)

const (
	minFreeDisk    = units.GiB
	firstChunkSize = 256 * units.KiB
	nextChunkSize  = 2 * units.MiB
	maxOpenAudio   = 4
	openAudioTTL   = 10 * time.Minute

	maxForeignVoices = 10000
	maxVoicesPage    = 100
	maxUpdateVoices  = 20
	statusTTL        = 150 * time.Second

	ErrAlreadyOwn       warpnet.WarpError = "voices: already added"
	ErrLowDiskSpace     warpnet.WarpError = "voices: less than 1 GB of free disk space is left"
	ErrUnsupportedVoice warpnet.WarpError = "voices: not an mp3 file"
	ErrTooLargeVoice    warpnet.WarpError = "voices: audio is too large: 36 MB is the maximum"
	ErrBadOffset        warpnet.WarpError = "voices: no audio at this offset"
	ErrWrongVoice       warpnet.WarpError = "voices: another voice in the answer"
)

type Storer interface {
	AddVoice(voice domain.Voice, audio []byte) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetWaiting(userId, voiceId string, isWaiting bool) error
	FinishCopying(userId, voiceId string, audio []byte) (domain.Voice, error)
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	SetForeignVoices(userId string, offset int, voices []domain.Voice) error
	GetAudio(audioKey string) ([]byte, error)
	ListKnownVoices() ([]domain.Voice, error)
	ListVoiceOwners(audioKey string) (userIds []string, err error)
	AddUpdates(authorId string, voices []domain.Voice) error
	ListUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
}

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type BlocksReader interface {
	IsBlocked(blockerId, blockeeId string) (bool, error)
}

type UsersReader interface {
	Get(userId string) (domain.User, error)
	GetByNodeID(nodeId string) (domain.User, error)
}

type PeersLister interface {
	Peers() []warpnet.WarpPeerID
}

// Library holds the voices of the owner and what is known about the others' ones, searches them
// and downloads their audio.
type Library struct {
	*downloads
	*searcher

	ownerId   string
	repo      Storer
	follows   FollowsReader
	dbPath    string
	minFree   uint64
	openAudio *expirable.LRU[string, []byte]

	addMx  sync.Mutex
	readMx sync.Mutex

	mx             sync.Mutex
	ownStatus      *domain.Voice
	ownStatusUntil time.Time
}

func NewLibrary(
	ownerId string,
	repo Storer,
	users UsersReader,
	follows FollowsReader,
	blocks BlocksReader,
	peers PeersLister,
	dbPath string,
) *Library {
	return &Library{
		downloads: newDownloads(ownerId, repo, users),
		searcher:  newSearcher(ownerId, repo, follows, blocks, users, peers),
		ownerId:   ownerId,
		repo:      repo,
		follows:   follows,
		dbPath:    dbPath,
		minFree:   minFreeDisk,
		openAudio: expirable.NewLRU[string, []byte](maxOpenAudio, nil, openAudioTTL),
	}
}

// ListVoices returns the stored voices: all of the owner, and of the others those that have been seen.
func (l *Library) ListVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
	voices, total, next, err := l.repo.ListVoices(userId, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	return event.VoicesResponse{UserId: userId, Voices: l.markAdded(voices), Total: total, Cursor: next}, nil
}

// KeepForeignVoices checks a page that the user's node has answered with, and remembers it for the time the node is away.
func (l *Library) KeepForeignVoices(userId string, cursor *string, answer []byte) (event.VoicesResponse, error) {
	var page event.VoicesResponse
	if err := readAnswer(answer, &page); err != nil {
		return event.VoicesResponse{}, err
	}
	offset := 0
	if cursor != nil && *cursor != "" {
		parsed, err := strconv.ParseUint(*cursor, 10, 31)
		if err != nil {
			return event.VoicesResponse{}, fmt.Errorf("voices: malformed cursor: %w", err)
		}
		offset = int(parsed) //#nosec
	}
	voices := cleanVoices(userId, page.Voices, maxVoicesPage)
	if err := l.repo.SetForeignVoices(userId, offset, voices); err != nil {
		log.Warnf("voices: remembering voices of %s: %v", userId, err)
	}
	total := min(max(page.Total, offset+len(voices)), maxForeignVoices)
	next := event.EndCursor
	if len(page.Voices) > 0 && offset+len(page.Voices) < total && page.Cursor != event.EndCursor {
		next = strconv.Itoa(offset + len(page.Voices))
	}
	return event.VoicesResponse{UserId: userId, Voices: l.markAdded(voices), Total: total, Cursor: next}, nil
}

// ReadForeignVoice checks a voice the user's node has answered with, and tells whether the owner has it too.
func (l *Library) ReadForeignVoice(userId, voiceId string, answer []byte) (domain.Voice, error) {
	var voice domain.Voice
	if err := readAnswer(answer, &voice); err != nil {
		return domain.Voice{}, err
	}
	if voice.Id != voiceId {
		return domain.Voice{}, ErrWrongVoice
	}
	return l.checkVoice(userId, voice)
}

// ReadForeignStatus checks what the user listens to, as the user's node has answered.
func (l *Library) ReadForeignStatus(userId string, answer []byte) (event.VoiceStatusResponse, error) {
	var status event.VoiceStatusResponse
	if err := readAnswer(answer, &status); err != nil {
		return event.VoiceStatusResponse{}, err
	}
	if status.Voice == nil {
		return event.VoiceStatusResponse{UserId: userId}, nil
	}
	voice, err := l.checkVoice(status.Voice.UserId, *status.Voice)
	if err != nil {
		return event.VoiceStatusResponse{}, err
	}
	return event.VoiceStatusResponse{UserId: userId, Voice: &voice}, nil
}

func (l *Library) Upload(fileName string, data []byte) (_ domain.Voice, isDuplicate bool, err error) {
	if len(data) > audio.MaxSize {
		return domain.Voice{}, false, ErrTooLargeVoice
	}
	track, err := audio.NewTrack(fileName, data)
	if errors.Is(err, audio.ErrNotMP3) {
		return domain.Voice{}, false, ErrUnsupportedVoice
	}
	if err != nil {
		return domain.Voice{}, false, err
	}

	l.addMx.Lock()
	defer l.addMx.Unlock()

	audioKey := track.Key()
	existing, err := l.repo.FindVoiceByAudio(l.ownerId, audioKey)
	if err == nil && !existing.IsCopying {
		return existing, true, nil
	}
	if err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
		return domain.Voice{}, false, err
	}
	if err := l.checkFreeSpace(); err != nil {
		return domain.Voice{}, false, err
	}
	if existing.IsCopying {
		finished, err := l.repo.FinishCopying(l.ownerId, existing.Id, track.Data())
		if err != nil {
			return domain.Voice{}, false, err
		}
		return finished, true, nil
	}
	voice := newVoice(l.ownerId, track)
	voice, err = l.repo.AddVoice(voice, track.Data())
	if err != nil {
		return domain.Voice{}, false, fmt.Errorf("voices: adding a voice: %w", err)
	}
	return voice, false, nil
}

// GetReadyVoice gives an own voice others may see: one with the audio in place.
func (l *Library) GetReadyVoice(voiceId string) (domain.Voice, error) {
	own, err := l.repo.GetVoice(l.ownerId, voiceId)
	if err == nil && own.IsCopying {
		return domain.Voice{}, database.ErrVoiceNotFound
	}
	return own, err
}

// GetStoredAudio gives a chunk of an own voice.
func (l *Library) GetStoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	own, err := l.repo.FindVoiceByAudio(l.ownerId, audioKey)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	if own.IsCopying {
		return event.VoiceAudioResponse{}, database.ErrVoiceNotFound
	}
	data, err := l.openStoredAudio(audioKey)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	return readAudioChunk(data, offset)
}

// ReadAudio gives a chunk of an own voice or of a downloaded one. It is not ready while more has to be downloaded.
func (l *Library) ReadAudio(audioKey string, offset int64) (chunk event.VoiceAudioResponse, isReady bool, err error) {
	chunk, err = l.GetStoredAudio(audioKey, offset)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return l.readAudio(audioKey, offset)
	}
	return chunk, err == nil, err
}

// Copy adds a voice of another user to the own ones. Its audio is still to be downloaded.
func (l *Library) Copy(source domain.Voice) (_ domain.Voice, isDuplicate bool, err error) {
	if source.UserId == l.ownerId {
		return domain.Voice{}, false, ErrAlreadyOwn
	}
	voice, err := cleanVoice(source.UserId, source)
	if err != nil {
		return domain.Voice{}, false, err
	}

	l.addMx.Lock()
	defer l.addMx.Unlock()

	existing, err := l.repo.FindVoiceByAudio(l.ownerId, voice.AudioKey)
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, database.ErrVoiceNotFound) {
		return domain.Voice{}, false, err
	}
	if err := l.checkFreeSpace(); err != nil {
		return domain.Voice{}, false, err
	}
	voice.Id = "" // the copy gets an id of its own
	voice.SourceUserId = voice.UserId
	voice.UserId = l.ownerId
	voice.CreatedAt = time.Now()
	voice, err = l.repo.AddVoice(voice, nil)
	if err != nil {
		return domain.Voice{}, false, err
	}
	return voice, false, nil
}

// ChooseCopySource finds a node to ask for the next chunk of a voice that the owner copies. There is none once
// the copy is ready or deleted, while another call asks for the same chunk, when the disk is full, or when
// nobody can give the audio now: then the copy waits.
func (l *Library) ChooseCopySource(voiceId string) (nodeId string, request event.GetVoiceAudioEvent, isFound bool) {
	copied, err := l.repo.GetVoice(l.ownerId, voiceId)
	if err != nil || !copied.IsCopying {
		return "", request, false
	}
	if err := l.checkFreeSpace(); err != nil {
		log.Warnf("voices: %s is not copied: %v", voiceId, err)
		return "", request, false
	}
	if !l.startForCopy(copied.AudioKey) {
		return "", request, false
	}
	nodeId, request, err = l.ChooseSource(copied.SourceUserId, copied.AudioKey)
	if err == nil {
		return nodeId, request, true
	}
	l.stopForCopy(copied.AudioKey)
	log.Warnf("voices: copying %s from %s: %v", voiceId, copied.SourceUserId, err)
	if err := l.repo.SetWaiting(l.ownerId, voiceId, true); err != nil {
		log.Errorf("voices: marking %s as waiting: %v", voiceId, err)
	}
	return "", request, false
}

// AddChunk takes the chunk the node has answered the request with. If the owner copies this voice, the
// copy is ready with the last chunk.
func (l *Library) AddChunk(nodeId string, request event.GetVoiceAudioEvent, answer []byte) (isCopied bool, err error) {
	isAdded, whole, err := l.addChunk(nodeId, request, answer)
	if err != nil || !isAdded {
		return false, err
	}
	own, err := l.repo.FindVoiceByAudio(l.ownerId, request.AudioKey)
	if errors.Is(err, database.ErrVoiceNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if own.IsCopying && whole != nil {
		l.remove(request.AudioKey)
		_, err = l.repo.FinishCopying(l.ownerId, own.Id, whole)
		return err == nil, err
	}
	if own.IsWaiting {
		return false, l.repo.SetWaiting(l.ownerId, own.Id, false)
	}
	return false, nil
}

func (l *Library) AddUpdate(authorId string, voices []domain.Voice) error {
	if authorId == l.ownerId || !l.isFollowed(authorId) {
		return nil
	}
	voices = cleanVoices(authorId, voices, maxUpdateVoices)
	if len(voices) == 0 {
		return nil
	}
	now := time.Now()
	for i := range voices {
		voices[i].CreatedAt = now
	}
	return l.repo.AddUpdates(authorId, voices)
}

func (l *Library) ListUpdates(limit *uint64, cursor *string) (event.VoicesResponse, error) {
	voices, total, next, err := l.repo.ListUpdates(l.isFollowed, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	return event.VoicesResponse{UserId: l.ownerId, Voices: l.markAdded(voices), Total: total, Cursor: next}, nil
}

func (l *Library) SetStatus(voice *domain.Voice) error {
	l.mx.Lock()
	defer l.mx.Unlock()
	if voice == nil {
		l.ownStatus = nil
		return nil
	}
	status, err := cleanVoice(voice.UserId, *voice)
	if err != nil {
		return err
	}
	l.ownStatus, l.ownStatusUntil = &status, time.Now().Add(statusTTL)
	return nil
}

func (l *Library) GetOwnStatus() *domain.Voice {
	l.mx.Lock()
	defer l.mx.Unlock()
	if l.ownStatus == nil || time.Now().After(l.ownStatusUntil) {
		return nil
	}
	voice := *l.ownStatus
	return &voice
}

func (l *Library) checkVoice(userId string, voice domain.Voice) (domain.Voice, error) {
	voice, err := cleanVoice(userId, voice)
	if err != nil {
		return domain.Voice{}, err
	}
	marked := l.markAdded([]domain.Voice{voice})
	return marked[0], nil
}

func (l *Library) checkFreeSpace() error {
	free, err := getFreeSpace(l.dbPath)
	if err != nil {
		return fmt.Errorf("voices: free disk space: %w", err)
	}
	if free < l.minFree {
		return ErrLowDiskSpace
	}
	return nil
}

func (l *Library) openStoredAudio(audioKey string) ([]byte, error) {
	l.readMx.Lock()
	defer l.readMx.Unlock()
	if data, ok := l.openAudio.Get(audioKey); ok {
		return data, nil
	}
	data, err := l.repo.GetAudio(audioKey)
	if err != nil {
		return nil, err
	}
	l.openAudio.Add(audioKey, data)
	return data, nil
}

func (l *Library) isFollowed(authorId string) bool {
	return l.follows.IsFollowing(l.ownerId, authorId)
}

func newVoice(ownerId string, track *audio.Track) domain.Voice {
	return domain.Voice{
		UserId:     ownerId,
		AudioKey:   track.Key(),
		Speaker:    track.Speaker(),
		Title:      track.Title(),
		DurationMs: track.Duration().Milliseconds(),
		Size:       track.Size(),
		CreatedAt:  time.Now(),
	}
}

// readAudioChunk takes the piece of an audio that starts at the offset. The first one is small, to start playing at once.
func readAudioChunk(data []byte, offset int64) (event.VoiceAudioResponse, error) {
	size := int64(len(data))
	if offset < 0 || offset >= size {
		return event.VoiceAudioResponse{}, ErrBadOffset
	}
	chunkSize := int64(nextChunkSize)
	if offset == 0 {
		chunkSize = firstChunkSize
	}
	end := min(offset+chunkSize, size)
	return event.VoiceAudioResponse{Offset: offset, Size: size, Data: data[offset:end]}, nil
}
