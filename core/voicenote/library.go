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

package voicenote

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/docker/go-units"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
)

const (
	minFreeDisk   = units.GiB
	firstPart     = 256 * units.KiB
	nextPart      = 2 * units.MiB
	maxOpenSounds = 4
	openSoundTTL  = 10 * time.Minute

	maxForeignVoices = 10000
	maxVoicesPage    = 100
	maxDuration      = 24 * time.Hour
	audioKeyLen      = 64
	maxCacheSize     = 2 * units.GiB
	cacheAge         = 7 * 24 * time.Hour

	ErrMalformedVoice   warpnet.WarpError = "voices: malformed voice"
	ErrAlreadyOwn       warpnet.WarpError = "This voice message is already in your voices"
	ErrLowDiskSpace     warpnet.WarpError = "Less than 1 GB of free disk space is left, the voice message was not added"
	ErrUnsupportedVoice warpnet.WarpError = "Only mp3 files can be added"
	ErrTooLargeVoice    warpnet.WarpError = "The voice message is too large: 36 MB is the maximum"
	ErrBadOffset        warpnet.WarpError = "voices: no sound at this offset"
)

type Storer interface {
	AddVoice(voice domain.Voice) (domain.Voice, error)
	UpdateVoice(userId, voiceId string, change func(voice *domain.Voice)) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	SetForeignVoices(userId string, offset int, voices []domain.Voice) error
	ListVoiceOwners(audioKey string) (userIds []string, err error)
	ListCopying(userId string) ([]domain.Voice, error)
	FinishCopying(userId, voiceId string) error
	AddSound(audioKey string, sound []byte) error
	GetSound(audioKey string) ([]byte, error)
	MarkPlayed(audioKey string) error
	CleanCachedSounds(maxSize int64, maxAge time.Duration) error
	AddUpdates(authorId string, voices []domain.Voice) error
	ListUpdates(isWanted func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
}

type HoldersFinder interface {
	Holders(audioKey string) (nodeIds []string)
}

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type FollowersPublisher interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) error
}

type FreeSpaceFunc func() (uint64, error)

func (f FreeSpaceFunc) Check() error {
	free, err := f()
	if err != nil {
		return fmt.Errorf("voices: free disk space: %w", err)
	}
	if free < minFreeDisk {
		return ErrLowDiskSpace
	}
	return nil
}

type Library struct {
	ownerId   string
	nodeId    string
	repo      Storer
	users     UsersReader
	follows   FollowsReader
	streamer  NodeStreamer
	publisher FollowersPublisher
	freeSpace FreeSpaceFunc
	holders   HoldersFinder
	open      *expirable.LRU[string, []byte]
	downloads *downloads
	pause     time.Duration

	adding  sync.Mutex
	reading sync.Mutex

	mx          sync.Mutex
	fresh       []freshVoice
	status      *domain.Voice
	statusUntil time.Time

	wake      chan struct{}
	stop      chan struct{}
	closeOnce sync.Once
}

func NewLibrary(
	ownerId, nodeId string,
	repo Storer,
	users UsersReader,
	follows FollowsReader,
	streamer NodeStreamer,
	publisher FollowersPublisher,
	freeSpace FreeSpaceFunc,
	holders HoldersFinder,
) *Library {
	return &Library{
		ownerId:   ownerId,
		nodeId:    nodeId,
		repo:      repo,
		users:     users,
		follows:   follows,
		streamer:  streamer,
		publisher: publisher,
		freeSpace: freeSpace,
		holders:   holders,
		open:      expirable.NewLRU[string, []byte](maxOpenSounds, nil, openSoundTTL),
		downloads: newDownloads(),
		pause:     copyPause,
		wake:      make(chan struct{}, 1),
		stop:      make(chan struct{}),
	}
}

func (l *Library) Voices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
	if userId == l.ownerId {
		return l.storedVoices(userId, limit, cursor)
	}
	offset := 0
	if cursor != nil && *cursor != "" {
		parsed, err := strconv.ParseUint(*cursor, 10, 31)
		if err != nil {
			return event.VoicesResponse{}, fmt.Errorf("voices: malformed cursor: %w", err)
		}
		offset = int(parsed) //#nosec
	}

	var resp event.VoicesResponse
	err := l.request(userId, event.PUBLIC_GET_VOICES, event.GetVoicesEvent{UserId: userId, Limit: limit, Cursor: cursor}, &resp)
	if errors.Is(err, ErrOldVersion) {
		return event.VoicesResponse{
			UserId: userId, Voices: []domain.Voice{}, Cursor: event.EndCursor, IsUnsupported: true,
		}, nil
	}
	if errors.Is(err, ErrOwnerOffline) {
		stored, err := l.storedVoices(userId, limit, cursor)
		stored.IsOffline = true
		return stored, err
	}
	if err != nil {
		return event.VoicesResponse{}, err
	}

	voices := cleanCards(userId, resp.Voices, maxVoicesPage)
	if err := l.repo.SetForeignVoices(userId, offset, voices); err != nil {
		log.Warnf("voices: remembering voices of %s: %v", userId, err)
	}
	total := min(max(resp.Total, offset+len(voices)), maxForeignVoices)
	next := event.EndCursor
	if len(resp.Voices) > 0 && offset+len(resp.Voices) < total && resp.Cursor != event.EndCursor {
		next = strconv.Itoa(offset + len(resp.Voices))
	}
	return event.VoicesResponse{UserId: userId, Voices: l.markAdded(voices), Total: total, Cursor: next}, nil
}

func (l *Library) storedVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
	voices, total, next, err := l.repo.ListVoices(userId, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	if userId != l.ownerId {
		voices = l.markAdded(voices)
	}
	return event.VoicesResponse{UserId: userId, Voices: voices, Total: total, Cursor: next}, nil
}

func (l *Library) markAdded(voices []domain.Voice) []domain.Voice {
	for i := range voices {
		if voices[i].UserId == l.ownerId {
			continue
		}
		own, err := l.repo.FindVoiceByAudio(l.ownerId, voices[i].AudioKey)
		voices[i].IsAdded = err == nil && !own.IsCopying
		voices[i].IsCopying, voices[i].IsWaiting = own.IsCopying, own.IsWaiting
	}
	return voices
}

func cleanCards(ownerId string, voices []domain.Voice, limit int) []domain.Voice {
	clean := make([]domain.Voice, 0, min(len(voices), limit))
	for _, voice := range voices {
		if len(clean) == limit {
			break
		}
		card, err := cleanVoice(ownerId, voice)
		if err != nil {
			log.Warnf("voices: a voice of %s is skipped: %v", ownerId, err)
			continue
		}
		clean = append(clean, card)
	}
	return clean
}

func cleanVoice(userId string, voice domain.Voice) (domain.Voice, error) {
	if _, err := ulid.ParseStrict(voice.Id); err != nil {
		return voice, fmt.Errorf("%w: id: %w", ErrMalformedVoice, err)
	}
	title := audio.CleanName(voice.Title)
	if title == "" || userId == "" || !isAudioKey(voice.AudioKey) {
		return voice, fmt.Errorf("%w: no title, owner or audio", ErrMalformedVoice)
	}
	if voice.Size <= 0 || voice.Size > audio.MaxSize {
		return voice, fmt.Errorf("%w: size", ErrMalformedVoice)
	}
	if voice.DurationMs <= 0 || voice.DurationMs > maxDuration.Milliseconds() {
		return voice, fmt.Errorf("%w: duration", ErrMalformedVoice)
	}
	if _, err := ulid.ParseStrict(voice.SourceUserId); err != nil {
		voice.SourceUserId = ""
	}
	return domain.Voice{
		Id:           voice.Id,
		UserId:       userId,
		AudioKey:     voice.AudioKey,
		Speaker:      audio.CleanName(voice.Speaker),
		Title:        title,
		Album:        audio.CleanName(voice.Album),
		DurationMs:   voice.DurationMs,
		Size:         voice.Size,
		SourceUserId: voice.SourceUserId,
		CreatedAt:    voice.CreatedAt,
	}, nil
}

func isAudioKey(key string) bool {
	return len(key) == audioKeyLen && strings.Trim(key, "0123456789abcdef") == ""
}

func (l *Library) Voice(userId, voiceId string) (domain.Voice, error) {
	if userId == l.ownerId {
		return l.repo.GetVoice(userId, voiceId)
	}
	var voice domain.Voice
	err := l.request(userId, event.PUBLIC_GET_VOICE, event.GetVoiceEvent{UserId: userId, VoiceId: voiceId}, &voice)
	if err != nil {
		return voice, err
	}
	if voice.Id != voiceId {
		return voice, fmt.Errorf("%w: another voice in the answer", ErrMalformedVoice)
	}
	voice, err = cleanVoice(userId, voice)
	if err != nil {
		return voice, err
	}
	return l.markAdded([]domain.Voice{voice})[0], nil
}

func (l *Library) Sound(userId, audioKey string, offset int64) (event.VoiceSoundResponse, error) {
	own, ownErr := l.repo.FindVoiceByAudio(l.ownerId, audioKey)
	if ownErr != nil && !errors.Is(ownErr, database.ErrVoiceNotFound) {
		return event.VoiceSoundResponse{}, ownErr
	}
	stored, err := l.StoredSound(audioKey, offset)
	if err == nil {
		if ownErr != nil && offset == 0 {
			if err := l.repo.MarkPlayed(audioKey); err != nil {
				log.Warnf("voices: marking a voice as played: %v", err)
			}
		}
		return stored, nil
	}
	if !errors.Is(err, database.ErrAudioNotFound) {
		return event.VoiceSoundResponse{}, err
	}
	if userId == l.ownerId {
		userId = own.SourceUserId
	}
	return l.downloadPart(userId, audioKey, offset)
}

func (l *Library) Upload(fileName string, data []byte) (_ domain.Voice, isDuplicate bool, err error) {
	if len(data) > audio.MaxSize {
		return domain.Voice{}, false, ErrTooLargeVoice
	}
	track, err := audio.ParseMP3(data)
	if errors.Is(err, audio.ErrNotMP3) {
		return domain.Voice{}, false, ErrUnsupportedVoice
	}
	if err != nil {
		return domain.Voice{}, false, err
	}

	l.adding.Lock()
	defer l.adding.Unlock()

	audioKey := audio.Key(track.Sound)
	existing, err := l.repo.FindVoiceByAudio(l.ownerId, audioKey)
	if err == nil && !existing.IsCopying {
		return existing, true, nil
	}
	if err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
		return domain.Voice{}, false, err
	}
	if err := l.freeSpace.Check(); err != nil {
		return domain.Voice{}, false, err
	}
	if err := l.repo.AddSound(audioKey, track.Sound); err != nil {
		return domain.Voice{}, false, fmt.Errorf("voices: storing the sound: %w", err)
	}
	if existing.IsCopying {
		if err := l.repo.FinishCopying(l.ownerId, existing.Id); err != nil {
			return domain.Voice{}, false, err
		}
		l.announce(existing.Id)
		existing.IsCopying, existing.IsWaiting = false, false
		return existing, true, nil
	}
	voice, err := l.repo.AddVoice(newCard(l.ownerId, fileName, audioKey, track))
	if err != nil {
		return domain.Voice{}, false, fmt.Errorf("voices: adding a voice: %w", err)
	}
	l.announce(voice.Id)
	return voice, false, nil
}

func newCard(ownerId, fileName, audioKey string, track audio.Track) domain.Voice {
	speaker, title := audio.NameFromFile(fileName)
	if speaker == "" {
		speaker = track.Artist
	}
	if title == "" {
		title = track.Title
	}
	return domain.Voice{
		Id:         ulid.Make().String(),
		UserId:     ownerId,
		AudioKey:   audioKey,
		Speaker:    speaker,
		Title:      title,
		DurationMs: track.Duration.Milliseconds(),
		Size:       int64(len(track.Sound)),
		CreatedAt:  time.Now(),
	}
}

func (l *Library) StoredSound(audioKey string, offset int64) (event.VoiceSoundResponse, error) {
	sound, err := l.openSound(audioKey)
	if err != nil {
		return event.VoiceSoundResponse{}, err
	}
	return partOf(sound, offset)
}

func (l *Library) openSound(audioKey string) ([]byte, error) {
	l.reading.Lock()
	defer l.reading.Unlock()
	if sound, ok := l.open.Get(audioKey); ok {
		return sound, nil
	}
	sound, err := l.repo.GetSound(audioKey)
	if err != nil {
		return nil, err
	}
	l.open.Add(audioKey, sound)
	return sound, nil
}

func partOf(sound []byte, offset int64) (event.VoiceSoundResponse, error) {
	size := int64(len(sound))
	if offset < 0 || offset >= size {
		return event.VoiceSoundResponse{}, ErrBadOffset
	}
	part := int64(nextPart)
	if offset == 0 {
		part = firstPart
	}
	return event.VoiceSoundResponse{Offset: offset, Size: size, Data: sound[offset:min(offset+part, size)]}, nil
}
