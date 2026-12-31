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
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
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

	ErrAlreadyOwn       warpnet.WarpError = "This voice message is already in your voices"
	ErrLowDiskSpace     warpnet.WarpError = "Less than 1 GB of free disk space is left, the voice message was not added"
	ErrUnsupportedVoice warpnet.WarpError = "Only mp3 files can be added"
	ErrTooLargeVoice    warpnet.WarpError = "The voice message is too large: 36 MB is the maximum"
	ErrBadOffset        warpnet.WarpError = "voices: no audio at this offset"

	copyRetry        = 30 * time.Second
	copyPause        = 100 * time.Millisecond
	copyLimitedPause = 10 * time.Second

	errStopped warpnet.WarpError = "voices: library is stopped"

	maxUpdateVoices = 20
	announceDelay   = time.Minute
	announcePause   = 20 * time.Second
)

const statusTTL = 150 * time.Second

type Storer interface {
	AddVoice(voice domain.Voice, audio []byte) (domain.Voice, error)
	GetVoice(userId, voiceId string) (domain.Voice, error)
	FindVoiceByAudio(userId, audioKey string) (domain.Voice, error)
	SetWaiting(userId, voiceId string, isWaiting bool) error
	FinishCopying(userId, voiceId string, audio []byte) (domain.Voice, error)
	ListVoices(userId string, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
	ListCopying(userId string) ([]domain.Voice, error)
	SetForeignVoices(userId string, offset int, voices []domain.Voice) error
	ListVoiceOwners(audioKey string) (userIds []string, err error)
	GetAudio(audioKey string) ([]byte, error)
	AddUpdates(authorId string, voices []domain.Voice) error
	ListUpdates(isFollowed func(authorId string) bool, limit *uint64, cursor *string) (voices []domain.Voice, total int, next string, err error)
}

type VoiceSearcher interface {
	FindHolders(audioKey string) (nodeIds []string)
	StartPublishing()
}

type FollowsReader interface {
	IsFollowing(ownerId, otherUserId string) bool
}

type FollowersPublisher interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) error
}

type unannouncedVoice struct {
	id      string
	addedAt time.Time
}

type UsersReader interface {
	Get(userId string) (domain.User, error)
}

type Library struct {
	ownerId    string
	nodeId     string
	repo       Storer
	users      UsersReader
	follows    FollowsReader
	nodes      *requester
	publisher  FollowersPublisher
	searcher   VoiceSearcher
	dbPath     string
	minFree    uint64
	openAudio  *expirable.LRU[string, []byte]
	downloads  *downloads
	chunkPause time.Duration

	addMx  sync.Mutex
	readMx sync.Mutex

	mx                  sync.Mutex
	unannounced         []unannouncedVoice
	isAnnounceScheduled bool
	isCopyingRunning    bool
	ownStatus           *domain.Voice
	ownStatusUntil      time.Time

	copyRequested chan struct{}
	stop          chan struct{}
	resumeOnce    sync.Once
	closeOnce     sync.Once
}

func NewLibrary(
	ownerId, nodeId string,
	repo Storer,
	users UsersReader,
	follows FollowsReader,
	streamer NodeStreamer,
	publisher FollowersPublisher,
	searcher VoiceSearcher,
	dbPath string,
) *Library {
	return &Library{
		ownerId:       ownerId,
		nodeId:        nodeId,
		repo:          repo,
		users:         users,
		follows:       follows,
		nodes:         newRequester(streamer),
		publisher:     publisher,
		searcher:      searcher,
		dbPath:        dbPath,
		minFree:       minFreeDisk,
		openAudio:     expirable.NewLRU[string, []byte](maxOpenAudio, nil, openAudioTTL),
		downloads:     newDownloads(),
		chunkPause:    copyPause,
		copyRequested: make(chan struct{}, 1),
		stop:          make(chan struct{}),
	}
}

func (l *Library) ListVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
	if userId == l.ownerId {
		l.resumeOnce.Do(l.startCopying)
		return l.listStoredVoices(userId, limit, cursor)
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
	if errors.Is(err, ErrOwnerOffline) {
		stored, err := l.listStoredVoices(userId, limit, cursor)
		stored.IsOffline = true
		return stored, err
	}
	if err != nil {
		return event.VoicesResponse{}, err
	}

	voices := cleanVoices(userId, resp.Voices, maxVoicesPage)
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

func (l *Library) GetVoice(userId, voiceId string) (domain.Voice, error) {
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

// GetAudio gives a chunk of an own voice, or passes on one from the nodes that have the audio.
func (l *Library) GetAudio(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	own, err := l.repo.FindVoiceByAudio(l.ownerId, audioKey)
	if err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
		return event.VoiceAudioResponse{}, err
	}
	if err == nil && !own.IsCopying {
		return l.GetStoredAudio(audioKey, offset)
	}
	if userId == l.ownerId {
		userId = own.SourceUserId
	}
	return l.downloadChunk(userId, audioKey, offset)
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
		l.announce(finished.Id)
		return finished, true, nil
	}
	voice := newVoice(l.ownerId, track)
	voice, err = l.repo.AddVoice(voice, track.Data())
	if err != nil {
		return domain.Voice{}, false, fmt.Errorf("voices: adding a voice: %w", err)
	}
	l.announce(voice.Id)
	return voice, false, nil
}

func (l *Library) GetStoredAudio(audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	data, err := l.openStoredAudio(audioKey)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	return readAudioChunk(data, offset)
}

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
	l.startCopying()
	return voice, false, nil
}

func (l *Library) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() { close(l.stop) })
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
	if voice == nil {
		l.setStatus(nil)
		return nil
	}
	status, err := cleanStatus(*voice)
	if err != nil {
		return err
	}
	l.setStatus(&status)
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

func (l *Library) GetStatus(userId string) (*domain.Voice, error) {
	if userId == l.ownerId {
		return l.GetOwnStatus(), nil
	}
	var resp event.VoiceStatusResponse
	err := l.request(userId, event.PUBLIC_GET_VOICE_STATUS, event.GetVoiceStatusEvent{UserId: userId}, &resp)
	if errors.Is(err, ErrOwnerOffline) {
		return nil, nil
	}
	if err != nil || resp.Voice == nil {
		return nil, err
	}
	status, err := cleanStatus(*resp.Voice)
	if err != nil {
		return nil, err
	}
	marked := l.markAdded([]domain.Voice{status})
	return &marked[0], nil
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

func (l *Library) listStoredVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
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

// startCopying copies the queued voices in the background until none is left.
func (l *Library) startCopying() {
	l.mx.Lock()
	defer l.mx.Unlock()
	if !l.isCopyingRunning {
		l.isCopyingRunning = true
		go l.runCopying()
		return
	}
	select {
	case l.copyRequested <- struct{}{}:
	default:
	}
}

func (l *Library) runCopying() {
	retry := time.NewTicker(copyRetry)
	defer retry.Stop()
	for {
		leftCount, err := l.copyQueued()
		if errors.Is(err, errStopped) {
			return
		}
		if err != nil {
			log.Errorf("voices: copying voices: %v", err)
		}
		if err == nil && leftCount == 0 && l.isCopyingOver() {
			return
		}
		select {
		case <-l.stop:
			return
		case <-l.copyRequested:
		case <-retry.C:
		}
	}
}

func (l *Library) isCopyingOver() bool {
	l.mx.Lock()
	defer l.mx.Unlock()
	l.isCopyingRunning = len(l.copyRequested) > 0
	return !l.isCopyingRunning
}

func (l *Library) sleep(d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-l.stop:
		return errStopped
	case <-timer.C:
		return nil
	}
}

func (l *Library) copyQueued() (leftCount int, err error) {
	voices, err := l.repo.ListCopying(l.ownerId)
	if err != nil {
		return 0, err
	}
	for _, voice := range voices {
		err := l.copyAudio(voice)
		if err == nil || errors.Is(err, database.ErrVoiceNotFound) {
			continue
		}
		if errors.Is(err, errStopped) {
			return leftCount, err
		}
		leftCount++
		log.Warnf("voices: copying %s from %s: %v", voice.Id, voice.SourceUserId, err)
		if err := l.setWaiting(voice, true); err != nil && !errors.Is(err, database.ErrVoiceNotFound) {
			return leftCount, err
		}
	}
	return leftCount, nil
}

func (l *Library) setWaiting(voice domain.Voice, isWaiting bool) error {
	if voice.IsWaiting == isWaiting {
		return nil
	}
	return l.repo.SetWaiting(l.ownerId, voice.Id, isWaiting)
}

func (l *Library) copyAudio(voice domain.Voice) error {
	if err := l.checkFreeSpace(); err != nil {
		return err
	}
	var data []byte
	restarts := 0
	for offset := int64(0); ; {
		if _, err := l.repo.GetVoice(l.ownerId, voice.Id); err != nil {
			return err
		}
		chunk, err := l.GetAudio(voice.SourceUserId, voice.AudioKey, offset)
		if errors.Is(err, ErrRateLimited) {
			if err := l.sleep(copyLimitedPause); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, ErrReplaced) && restarts < maxDownloads {
			restarts++
			offset, data = 0, nil
			continue
		}
		if err != nil {
			return err
		}
		if err := l.setWaiting(voice, false); err != nil {
			return err
		}
		voice.IsWaiting = false
		data = append(data, chunk.Data...)
		if offset += int64(len(chunk.Data)); offset >= chunk.Size {
			break
		}
		if err := l.sleep(l.chunkPause); err != nil {
			return err
		}
	}
	if _, err := l.repo.FinishCopying(l.ownerId, voice.Id, data); err != nil {
		return err
	}
	l.announce(voice.Id)
	return nil
}

func (l *Library) downloadChunk(userId, audioKey string, offset int64) (event.VoiceAudioResponse, error) {
	d := l.downloads.get(audioKey)
	d.mx.Lock()
	defer d.mx.Unlock()
	if offset < 0 || (d.size > 0 && offset >= d.size) {
		return event.VoiceAudioResponse{}, ErrBadOffset
	}
	for !d.isComplete && int64(len(d.data)) <= offset {
		if err := l.downloadNext(d, userId, audioKey); err != nil {
			return event.VoiceAudioResponse{}, err
		}
	}
	chunk, err := readAudioChunk(d.data, offset)
	if err != nil {
		return event.VoiceAudioResponse{}, err
	}
	chunk.Size = d.size
	isLast := offset+int64(len(chunk.Data)) == d.size
	if isLast {
		l.downloads.active.Remove(audioKey) // the clients keep what they have played
	}
	return chunk, nil
}

func (l *Library) downloadNext(d *download, userId, audioKey string) error {
	nodeIds, err := l.findHolders(d, userId, audioKey)
	for _, nodeId := range nodeIds {
		if d.isFromOneNode && d.lastSource != "" && d.lastSource != nodeId {
			d.reset()
		}
		var chunk event.VoiceAudioResponse
		chunkErr := l.nodes.request(nodeId, event.PUBLIC_GET_VOICE_AUDIO, event.GetVoiceAudioEvent{
			UserId: userId, AudioKey: audioKey, Offset: int64(len(d.data)),
		}, &chunk)
		if chunkErr == nil {
			chunkErr = d.add(nodeId, chunk)
		}
		if chunkErr == nil {
			return l.finishIfComplete(d, audioKey)
		}
		log.Debugf("voices: a chunk of an audio from %s: %v", nodeId, chunkErr)
		if !errors.Is(err, ErrRateLimited) {
			err = chunkErr
		}
	}
	if err == nil {
		return ErrNoHolders
	}
	return err
}

func (l *Library) finishIfComplete(d *download, audioKey string) error {
	if int64(len(d.data)) < d.size {
		return nil
	}
	if audio.HashData(d.data) == audioKey {
		d.isComplete = true
		return nil
	}
	log.Warnf("voices: a replaced audio from %v is dropped", d.sources)
	if len(d.sources) == 1 {
		d.banned = append(d.banned, d.sources[0])
		l.downloads.distrusted.Add(d.sources[0], struct{}{})
	}
	d.isFromOneNode = true
	d.reset()
	return ErrReplaced
}

func (l *Library) findHolders(d *download, userId, audioKey string) (nodeIds []string, err error) {
	userIds, err := l.repo.ListVoiceOwners(audioKey)
	if err != nil {
		return nil, fmt.Errorf("voices: owners of an audio: %w", err)
	}
	found := []string{d.lastSource}
	var userErr error
	for _, id := range append([]string{userId}, userIds...) {
		if id == l.ownerId {
			continue
		}
		user, err := l.users.Get(id)
		if err != nil {
			userErr = err
			continue
		}
		found = append(found, user.NodeId)
	}
	found = append(found, l.searcher.FindHolders(audioKey)...)

	var distrusted []string
	for _, nodeId := range found {
		isKnown := slices.Contains(nodeIds, nodeId) || slices.Contains(distrusted, nodeId)
		if nodeId == "" || nodeId == l.nodeId || isKnown || slices.Contains(d.banned, nodeId) {
			continue
		}
		if l.downloads.distrusted.Contains(nodeId) {
			distrusted = append(distrusted, nodeId)
			continue
		}
		nodeIds = append(nodeIds, nodeId)
	}
	return append(nodeIds, distrusted...), userErr
}

// announce tells the followers about an own voice a while later: it may still be renamed or deleted.
func (l *Library) announce(voiceId string) {
	l.searcher.StartPublishing()

	l.mx.Lock()
	defer l.mx.Unlock()
	l.unannounced = append(l.unannounced, unannouncedVoice{id: voiceId, addedAt: time.Now()})
	if !l.isAnnounceScheduled {
		l.isAnnounceScheduled = true
		time.AfterFunc(announceDelay, l.announceNext)
	}
}

func (l *Library) announceNext() {
	select {
	case <-l.stop:
		return
	default:
	}
	addedBefore := time.Now().Add(-announceDelay)
	if err := l.announceAddedBefore(addedBefore); err != nil {
		log.Errorf("voices: telling followers about new voices: %v", err)
	}

	l.mx.Lock()
	defer l.mx.Unlock()
	l.isAnnounceScheduled = len(l.unannounced) > 0
	if l.isAnnounceScheduled {
		time.AfterFunc(announcePause, l.announceNext)
	}
}

func (l *Library) takeUnannounced(addedBefore time.Time) (voiceIds []string) {
	l.mx.Lock()
	defer l.mx.Unlock()
	for len(l.unannounced) > 0 && len(voiceIds) < maxUpdateVoices && !l.unannounced[0].addedAt.After(addedBefore) {
		voiceIds = append(voiceIds, l.unannounced[0].id)
		l.unannounced = l.unannounced[1:]
	}
	return voiceIds
}

func (l *Library) announceAddedBefore(addedBefore time.Time) error {
	var voices []domain.Voice
	for _, voiceId := range l.takeUnannounced(addedBefore) {
		voice, err := l.repo.GetVoice(l.ownerId, voiceId)
		if errors.Is(err, database.ErrVoiceNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		voices = append(voices, voice)
	}
	voices = cleanVoices(l.ownerId, voices, maxUpdateVoices)
	if len(voices) == 0 {
		return nil
	}
	slices.Reverse(voices)
	bt, err := json.Marshal(event.VoiceUpdateEvent{UserId: l.ownerId, Voices: voices})
	if err != nil {
		return err
	}
	return l.publisher.PublishUpdateToFollowers(l.ownerId, event.PUBLIC_POST_VOICE_UPDATE, bt)
}

func (l *Library) isFollowed(authorId string) bool {
	return l.follows.IsFollowing(l.ownerId, authorId)
}

func (l *Library) setStatus(voice *domain.Voice) {
	l.mx.Lock()
	defer l.mx.Unlock()
	l.ownStatus, l.ownStatusUntil = voice, time.Now().Add(statusTTL)
}

func (l *Library) request(userId string, path stream.WarpRoute, request, response any) error {
	user, err := l.users.Get(userId)
	if err != nil {
		return err
	}
	return l.nodes.request(user.NodeId, path, request, response)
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

func cleanStatus(voice domain.Voice) (domain.Voice, error) {
	if voice.UserId == "" {
		return voice, fmt.Errorf("%w: no owner", ErrMalformedVoice)
	}
	return cleanVoice(voice.UserId, voice)
}
