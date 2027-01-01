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
	"fmt"
	"strconv"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

const (
	maxOthersVoices = 10000
	maxVoicesPage   = 100

	ErrWrongVoice warpnet.WarpError = "voices: another voice in the response"
)

type OthersVoicesStorer interface {
	ListVoices(userId string, limit *uint64, cursor *string) (domain.VoicesPage, error)
	SetOthersVoicesWithTTL(userId string, offset int, voices []domain.Voice) error
}

// othersVoices reads what the nodes of other users tell about their voices, and remembers it for the time
// they are away.
type othersVoices struct {
	repo  OthersVoicesStorer
	marks *ownMarks
}

func newOthersVoices(repo OthersVoicesStorer, marks *ownMarks) *othersVoices {
	return &othersVoices{repo: repo, marks: marks}
}

// ListOthersVoices returns the voices of the user that have been seen lately.
func (f *othersVoices) ListOthersVoices(userId string, limit *uint64, cursor *string) (event.VoicesResponse, error) {
	page, err := f.repo.ListVoices(userId, limit, cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	voices := f.marks.markAll(page.Voices)
	return event.VoicesResponse{UserId: userId, Voices: voices, Total: page.Total, Cursor: page.Cursor}, nil
}

// ReadVoicesPage checks a page of the user's list and remembers it.
func (f *othersVoices) ReadVoicesPage(userId string, cursor *string, resp []byte) (event.VoicesResponse, error) {
	var page event.VoicesResponse
	if err := readResponse(resp, &page); err != nil {
		return event.VoicesResponse{}, err
	}
	offset, err := parseOffset(cursor)
	if err != nil {
		return event.VoicesResponse{}, err
	}
	voices := cleanVoices(userId, page.Voices, maxVoicesPage)
	if err := f.repo.SetOthersVoicesWithTTL(userId, offset, voices); err != nil {
		log.Warnf("voices: remembering voices of %s: %v", userId, err)
	}
	total := min(max(page.Total, offset+len(voices)), maxOthersVoices)
	next := event.EndCursor
	if len(page.Voices) > 0 && offset+len(page.Voices) < total && page.Cursor != event.EndCursor {
		next = strconv.Itoa(offset + len(page.Voices))
	}
	return event.VoicesResponse{UserId: userId, Voices: f.marks.markAll(voices), Total: total, Cursor: next}, nil
}

func (f *othersVoices) ReadVoice(userId, voiceId string, resp []byte) (domain.Voice, error) {
	var voice domain.Voice
	if err := readResponse(resp, &voice); err != nil {
		return domain.Voice{}, err
	}
	if voice.Id != voiceId {
		return domain.Voice{}, ErrWrongVoice
	}
	voice, err := cleanVoice(userId, voice)
	if err != nil {
		return domain.Voice{}, err
	}
	return f.marks.mark(voice), nil
}

// ReadStatus checks what the user listens to: it may be a voice of somebody else.
func (f *othersVoices) ReadStatus(userId string, resp []byte) (event.VoiceStatusResponse, error) {
	var status event.VoiceStatusResponse
	if err := readResponse(resp, &status); err != nil {
		return event.VoiceStatusResponse{}, err
	}
	if status.Voice == nil {
		return event.VoiceStatusResponse{UserId: userId}, nil
	}
	voice, err := cleanVoice(status.Voice.UserId, *status.Voice)
	if err != nil {
		return event.VoiceStatusResponse{}, err
	}
	voice = f.marks.mark(voice)
	return event.VoiceStatusResponse{UserId: userId, Voice: &voice}, nil
}

func parseOffset(cursor *string) (int, error) {
	if cursor == nil || *cursor == "" {
		return 0, nil
	}
	offset, err := strconv.ParseUint(*cursor, 10, 31)
	if err != nil {
		return 0, fmt.Errorf("voices: malformed cursor: %w", err)
	}
	return int(offset), nil //#nosec
}
