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

//nolint:all
package voice

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/audio"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/docker/go-units"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
)

const (
	me     = "me"
	friend = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	second = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

type users struct{}

func (users) Get(userId string) (domain.User, error) {
	if userId == "stranger" {
		return domain.User{}, database.ErrUserNotFound
	}
	return domain.User{Id: userId, NodeId: "node-" + userId}, nil
}

type onlyFriend struct{}

func (onlyFriend) IsFollowing(ownerId, otherUserId string) bool {
	return ownerId == me && otherUserId == friend
}

type spares struct {
	nodeIds         []string
	publishingCount atomic.Int32
}

func (s *spares) FindHolders(string) []string { return s.nodeIds }

func (s *spares) StartPublishing() { s.publishingCount.Add(1) }

type followers struct {
	mx      sync.Mutex
	updates []event.VoiceUpdateEvent
}

func (f *followers) getUpdatesCount() int {
	f.mx.Lock()
	defer f.mx.Unlock()
	return len(f.updates)
}

func (f *followers) PublishUpdateToFollowers(ownerId, dest string, bt []byte) error {
	var update event.VoiceUpdateEvent
	if ownerId != me || dest != event.PUBLIC_POST_VOICE_UPDATE {
		return errors.New("wrong address")
	}
	if err := json.Unmarshal(bt, &update); err != nil {
		return err
	}
	f.mx.Lock()
	defer f.mx.Unlock()
	f.updates = append(f.updates, update)
	return nil
}

type holder struct {
	sound []byte
	err   error
}

type ask struct {
	nodeId string
	offset int64
}

type fakeNetwork struct {
	mx      sync.Mutex
	holders map[string]*holder
	voices  []domain.Voice
	status  *domain.Voice
	asked   []ask
	before  func(a ask)
}

func (n *fakeNetwork) set(userId string, h *holder) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.holders["node-"+userId] = h
}

func (n *fakeNetwork) listOffsets(userId string) (offsets []int64) {
	n.mx.Lock()
	defer n.mx.Unlock()
	for _, a := range n.asked {
		if a.nodeId == "node-"+userId {
			offsets = append(offsets, a.offset)
		}
	}
	return offsets
}

func (n *fakeNetwork) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	if path == event.PUBLIC_GET_VOICE_AUDIO && n.before != nil {
		n.before(ask{nodeId, data.(event.GetVoiceAudioEvent).Offset})
	}
	n.mx.Lock()
	defer n.mx.Unlock()
	h, ok := n.holders[nodeId]
	if !ok {
		return nil, warpnet.ErrNodeIsOffline
	}
	switch path {
	case event.PUBLIC_GET_VOICES:
		if h.err != nil {
			return nil, h.err
		}
		return json.Marshal(event.VoicesResponse{UserId: "liar", Voices: n.voices, Total: len(n.voices), Cursor: "50"})
	case event.PUBLIC_GET_VOICE_STATUS:
		return json.Marshal(event.VoiceStatusResponse{UserId: "liar", Voice: n.status})
	case event.PUBLIC_GET_VOICE_AUDIO:
		offset := data.(event.GetVoiceAudioEvent).Offset
		n.asked = append(n.asked, ask{nodeId, offset})
		if h.err != nil {
			return nil, h.err
		}
		part, err := readAudioChunk(h.sound, offset)
		if err != nil {
			return json.Marshal(event.ResponseError{Code: 500, Message: err.Error()})
		}
		return json.Marshal(part)
	}
	return nil, errors.New("unknown path")
}

func newTestAudio(size int) []byte { return bytes.Repeat([]byte("sound"), size/5+1)[:size] }

func newTestVoice(sound []byte) domain.Voice {
	return domain.Voice{
		Id: ulid.Make().String(), UserId: friend, AudioKey: audio.HashData(sound), Speaker: "Артист", Title: "Запись",
		DurationMs: 1000, Size: int64(len(sound)),
	}
}

func newLibrary(t *testing.T, node NodeStreamer) (*Library, *database.VoiceRepo) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	require.NoError(t, database.NewAuthRepo(db, "test").Authenticate("test", "test"))
	repo := database.NewVoiceRepo(db)
	l := NewLibrary(me, "node-me", repo, users{}, onlyFriend{}, node, &followers{}, &spares{}, db.Path())
	l.chunkPause, l.minFree = 0, 0
	l.isCopyingRunning = true // most tests copy step by step
	t.Cleanup(l.Close)
	return l, repo
}

func newNetwork(sound []byte) *fakeNetwork {
	return &fakeNetwork{holders: map[string]*holder{"node-" + friend: {sound: sound}}, voices: []domain.Voice{newTestVoice(sound)}}
}

func listen(l *Library, userId, audioKey string) (heard []byte, err error) {
	for {
		part, err := l.GetAudio(userId, audioKey, int64(len(heard)))
		if err != nil {
			return heard, err
		}
		if heard = append(heard, part.Data...); int64(len(heard)) >= part.Size {
			return heard, nil
		}
	}
}

func TestLibrary_ForeignListIsCleanedAndRemembered(t *testing.T) {
	network := newNetwork(newTestAudio(10))
	network.voices[0].IsCopying = true
	network.voices = append(network.voices, domain.Voice{Id: "../x"})
	l, _ := newLibrary(t, network)

	list, err := l.ListVoices(friend, nil, nil)
	require.NoError(t, err)
	require.Equal(t, friend, list.UserId)
	require.Len(t, list.Voices, 1)
	require.False(t, list.Voices[0].IsCopying)
	require.False(t, list.Voices[0].IsAdded)
	require.Equal(t, event.EndCursor, list.Cursor)

	network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
	list, err = l.ListVoices(friend, nil, nil)
	require.NoError(t, err)
	require.True(t, list.IsOffline)
	require.Len(t, list.Voices, 1)
}

func TestLibrary_ListenedVoiceIsNotKept(t *testing.T) {
	sound := newTestAudio(3 * units.MiB)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	heard, err := listen(l, friend, audio.HashData(sound))
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
	require.Equal(t, []int64{0, 256 << 10, 256<<10 + 2<<20}, network.listOffsets(friend))
	require.Zero(t, l.downloads.active.Len())
	_, err = repo.GetAudio(audio.HashData(sound))
	require.ErrorIs(t, err, database.ErrAudioNotFound)

	network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
	_, err = listen(l, friend, audio.HashData(sound))
	require.ErrorIs(t, err, ErrOwnerOffline)
}

func TestLibrary_BrokenDownloadContinuesFromAnotherHolder(t *testing.T) {
	sound := newTestAudio(5 * units.MiB)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	voice := newTestVoice(sound)
	voice.UserId = second
	require.NoError(t, repo.SetForeignVoices(second, 0, []domain.Voice{voice}))
	network.set(second, &holder{sound: sound})
	network.before = func(a ask) {
		if a.nodeId == "node-"+friend && a.offset > 1<<20 {
			network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
		}
	}
	heard, err := listen(l, friend, audio.HashData(sound))
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
	require.Equal(t, []int64{256<<10 + 2<<20, 256<<10 + 4<<20}, network.listOffsets(second))
}

func TestLibrary_ReplacedSoundIsDroppedAndTakenFromAnotherOwner(t *testing.T) {
	sound := newTestAudio(3 * units.MiB)
	forged := bytes.Clone(sound)
	forged[len(forged)-1] ^= 1
	network := newNetwork(forged)
	l, repo := newLibrary(t, network)
	key := audio.HashData(sound)

	_, err := listen(l, friend, key)
	require.ErrorIs(t, err, ErrReplaced)
	_, err = repo.GetAudio(key)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
	_, err = listen(l, friend, key)
	require.ErrorIs(t, err, ErrNoHolders)

	voice := newTestVoice(sound)
	voice.UserId, voice.SourceUserId = "stranger", second
	require.NoError(t, repo.SetForeignVoices("stranger", 0, []domain.Voice{voice}))
	network.set(second, &holder{sound: sound})
	heard, err := listen(l, friend, key)
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
	require.Equal(t, int64(0), network.listOffsets(second)[0])
}

func TestLibrary_MixedReplacedSoundIsTakenWholeFromOneOwner(t *testing.T) {
	sound := newTestAudio(3 * units.MiB)
	forged := bytes.Clone(sound)
	forged[0] ^= 1
	network := newNetwork(forged)
	l, repo := newLibrary(t, network)
	voice := newTestVoice(sound)
	voice.UserId = second
	require.NoError(t, repo.SetForeignVoices(second, 0, []domain.Voice{voice}))
	network.set(second, &holder{sound: sound})
	isBroken := false
	network.before = func(a ask) {
		if a.nodeId == "node-"+friend && a.offset > 0 && !isBroken {
			isBroken = true
			network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
		}
	}
	_, err := listen(l, friend, audio.HashData(sound))
	require.ErrorIs(t, err, ErrReplaced)
	network.set(friend, &holder{sound: forged})

	_, err = listen(l, friend, audio.HashData(sound))
	require.ErrorIs(t, err, ErrReplaced)
	heard, err := listen(l, friend, audio.HashData(sound))
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
}

func TestLibrary_FullDiskStillPlays(t *testing.T) {
	sound := newTestAudio(units.MiB)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	l.minFree = math.MaxUint64
	heard, err := listen(l, friend, audio.HashData(sound))
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
	_, err = repo.GetAudio(audio.HashData(sound))
	require.ErrorIs(t, err, database.ErrAudioNotFound)
	_, _, err = l.Copy(newTestVoice(sound))
	require.ErrorIs(t, err, ErrLowDiskSpace)
}

func TestLibrary_InterruptedCopyContinuesFromTheSamePlace(t *testing.T) {
	sound := newTestAudio(5 * units.MiB)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	voice, isDuplicate, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	require.False(t, isDuplicate)
	require.True(t, voice.IsCopying)
	require.Equal(t, me, voice.UserId)
	require.Equal(t, friend, voice.SourceUserId)

	network.before = func(a ask) {
		if a.offset > 1<<20 {
			network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
		}
	}
	_, err = l.copyQueued()
	require.NoError(t, err)
	voice, err = repo.GetVoice(me, voice.Id)
	require.NoError(t, err)
	require.True(t, voice.IsWaiting)

	network.before = nil
	network.set(friend, &holder{sound: sound})
	_, err = l.copyQueued()
	require.NoError(t, err)
	require.Equal(t, 1, len(slices.DeleteFunc(network.listOffsets(friend), func(o int64) bool { return o != 0 })))
	voice, err = repo.GetVoice(me, voice.Id)
	require.NoError(t, err)
	require.False(t, voice.IsCopying)
	require.False(t, voice.IsWaiting)

	network.set(friend, &holder{err: warpnet.ErrNodeIsOffline})
	l.openAudio.Purge()
	heard, err := listen(l, me, voice.AudioKey)
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))

	again, isDuplicate, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	require.True(t, isDuplicate)
	require.Equal(t, voice.Id, again.Id)
	network.set(friend, &holder{sound: sound})
	list, err := l.ListVoices(friend, nil, nil)
	require.NoError(t, err)
	require.True(t, list.Voices[0].IsAdded)
}

func TestLibrary_VoiceDeletedWhileCopied(t *testing.T) {
	sound := newTestAudio(5 * units.MiB)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	voice, _, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	network.before = func(a ask) {
		if a.offset == 256<<10 {
			require.NoError(t, repo.DeleteVoice(me, voice.Id))
		}
	}
	_, err = l.copyQueued()
	require.NoError(t, err)
	require.Len(t, network.listOffsets(friend), 2)
	_, err = repo.GetAudio(voice.AudioKey)
	require.ErrorIs(t, err, database.ErrAudioNotFound)
}

func isCopied(l *Library, voiceId string) func() bool {
	return func() bool {
		stored, err := l.repo.GetVoice(me, voiceId)
		l.mx.Lock()
		defer l.mx.Unlock()
		return err == nil && !stored.IsCopying && !l.isCopyingRunning
	}
}

func TestLibrary_CopyingRunsOnlyWhileThereIsSomethingToCopy(t *testing.T) {
	first, second := newTestAudio(3*units.MiB), newTestAudio(units.MiB)
	network := newNetwork(first)
	l, _ := newLibrary(t, network)
	l.isCopyingRunning = false
	voice, _, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	require.Eventually(t, isCopied(l, voice.Id), 5*time.Second, 10*time.Millisecond)

	network.set(friend, &holder{sound: second})
	voice, _, err = l.Copy(newTestVoice(second))
	require.NoError(t, err)
	require.Eventually(t, isCopied(l, voice.Id), 5*time.Second, 10*time.Millisecond)
	l.Close()
	l.Close()
}

func TestLibrary_InterruptedCopyResumesWhenOwnVoicesAreOpened(t *testing.T) {
	sound := newTestAudio(3 * units.MiB)
	network := newNetwork(sound)
	l, _ := newLibrary(t, network)
	voice, _, err := l.Copy(network.voices[0])
	require.NoError(t, err)

	l.isCopyingRunning = false
	_, err = l.ListVoices(friend, nil, nil)
	require.NoError(t, err)
	require.False(t, l.isCopyingRunning)
	_, err = l.ListVoices(me, nil, nil)
	require.NoError(t, err)
	require.Eventually(t, isCopied(l, voice.Id), 5*time.Second, 10*time.Millisecond)
}

type oneVoiceStore struct {
	Storer
	voice domain.Voice
}

func (s *oneVoiceStore) GetVoice(string, string) (domain.Voice, error) { return s.voice, nil }

func TestLibrary_AnnouncesByItselfAndStops(t *testing.T) {
	l, _ := newLibrary(t, newNetwork(newTestAudio(10)))
	sent := l.publisher.(*followers)
	voice := newVoiceFor(me)
	l.repo = &oneVoiceStore{voice: voice} // the database waits for goroutines outside the bubble
	synctest.Test(t, func(t *testing.T) {
		l.stop = make(chan struct{})
		for range maxUpdateVoices + 1 {
			l.announce(voice.Id)
		}
		time.Sleep(announceDelay - time.Second)
		synctest.Wait()
		require.Zero(t, sent.getUpdatesCount())
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 1, sent.getUpdatesCount())
		time.Sleep(announcePause)
		synctest.Wait()
		require.Equal(t, 2, sent.getUpdatesCount())
		l.Close()
	})
	require.False(t, l.isAnnounceScheduled)
	require.Positive(t, l.searcher.(*spares).publishingCount.Load())
}

func newVoiceFor(userId string) domain.Voice {
	voice := newTestVoice(newTestAudio(10))
	voice.UserId = userId
	return voice
}

func TestLibrary_CopyRefuses(t *testing.T) {
	l, _ := newLibrary(t, newNetwork(newTestAudio(10)))
	own := newTestVoice(newTestAudio(10))
	own.UserId = me
	_, _, err := l.Copy(own)
	require.ErrorIs(t, err, ErrAlreadyOwn)
	for name, change := range map[string]func(v *domain.Voice){
		"id":       func(v *domain.Voice) { v.Id = "../" },
		"title":    func(v *domain.Voice) { v.Title = "\x00" },
		"owner":    func(v *domain.Voice) { v.UserId = "" },
		"audio":    func(v *domain.Voice) { v.AudioKey = strings.Repeat("Z", 64) },
		"size":     func(v *domain.Voice) { v.Size = audio.MaxSize + 1 },
		"duration": func(v *domain.Voice) { v.DurationMs = 0 },
	} {
		voice := newTestVoice(newTestAudio(10))
		change(&voice)
		_, _, err := l.Copy(voice)
		require.ErrorIs(t, err, ErrMalformedVoice, name)
	}
}

func TestLibrary_HolderFromAudioTagsServesAStrangersVoice(t *testing.T) {
	sound := newTestAudio(units.MiB)
	network := newNetwork(sound)
	l, _ := newLibrary(t, network)
	_, err := listen(l, "stranger", audio.HashData(sound))
	require.ErrorIs(t, err, database.ErrUserNotFound)
	l.searcher = &spares{nodeIds: []string{"node-gone", "node-" + friend}}
	heard, err := listen(l, "stranger", audio.HashData(sound))
	require.NoError(t, err)
	require.True(t, bytes.Equal(sound, heard))
}

func TestLibrary_NewVoicesAreAnnouncedOnceAndLater(t *testing.T) {
	sound := newTestAudio(10)
	network := newNetwork(sound)
	l, repo := newLibrary(t, network)
	sent := l.publisher.(*followers)
	voice, _, err := l.Copy(network.voices[0])
	require.NoError(t, err)
	_, err = l.copyQueued()
	require.NoError(t, err)
	l.announce("deleted meanwhile")
	_, err = repo.EditVoice(domain.Voice{Id: voice.Id, UserId: me, Title: "Исправлено"})
	require.NoError(t, err)

	require.NoError(t, l.announceAddedBefore(time.Now().Add(-announceDelay)))
	require.Empty(t, sent.updates)
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates, 1)
	require.Equal(t, me, sent.updates[0].UserId)
	require.Equal(t, "Исправлено", sent.updates[0].Voices[0].Title)

	for range maxUpdateVoices + 5 {
		l.announce(voice.Id)
	}
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates[1].Voices, maxUpdateVoices)
	require.NoError(t, l.announceAddedBefore(time.Now()))
	require.Len(t, sent.updates[2].Voices, 5)
}

func TestLibrary_UpdatesComeOnlyFromFollowed(t *testing.T) {
	l, _ := newLibrary(t, newNetwork(newTestAudio(10)))
	voice := newTestVoice(newTestAudio(10))
	voice.CreatedAt = time.Now().Add(1000 * time.Hour)
	require.NoError(t, l.AddUpdate("stranger", []domain.Voice{voice}))
	require.NoError(t, l.AddUpdate(friend, []domain.Voice{voice, {Id: "../x"}}))

	updates, err := l.ListUpdates(nil, nil)
	require.NoError(t, err)
	require.Len(t, updates.Voices, 1)
	require.Equal(t, friend, updates.Voices[0].UserId)
	require.WithinDuration(t, time.Now(), updates.Voices[0].CreatedAt, time.Minute)
	require.False(t, updates.Voices[0].IsAdded)
}

func TestLibrary_Status(t *testing.T) {
	network := newNetwork(newTestAudio(10))
	l, _ := newLibrary(t, network)
	voice := newTestVoice(newTestAudio(10))
	require.Error(t, l.SetStatus(&domain.Voice{Id: "x"}))
	require.Nil(t, l.GetOwnStatus())

	require.NoError(t, l.SetStatus(&voice))
	own, err := l.GetStatus(me)
	require.NoError(t, err)
	require.Equal(t, voice.Id, own.Id)
	l.ownStatusUntil = time.Now().Add(-time.Second)
	require.Nil(t, l.GetOwnStatus())
	require.NoError(t, l.SetStatus(&voice))
	require.NoError(t, l.SetStatus(nil))
	require.Nil(t, l.GetOwnStatus())

	theirs, err := l.GetStatus(friend)
	require.NoError(t, err)
	require.Nil(t, theirs)
	network.status = &domain.Voice{Id: "../x", UserId: second}
	_, err = l.GetStatus(friend)
	require.Error(t, err)
	voice.UserId = second
	network.status = &voice
	theirs, err = l.GetStatus(friend)
	require.NoError(t, err)
	require.Equal(t, second, theirs.UserId)
	theirs, err = l.GetStatus(second)
	require.NoError(t, err)
	require.Nil(t, theirs)
}
