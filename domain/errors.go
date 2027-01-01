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

package domain

// DomainError is a constant error: the storage returns it and the logic over it looks for it, without
// knowing each other.
type DomainError string

func (e DomainError) Error() string {
	return string(e)
}

const (
	ErrUserNotFound      DomainError = "user not found"
	ErrUserAlreadyExists DomainError = "user already exists"
	ErrTweetNotFound     DomainError = "tweet not found"
	ErrReplyNotFound     DomainError = "reply not found"
	ErrViewsNotFound     DomainError = "views not found"
	ErrChatNotFound      DomainError = "chat not found"
	ErrMediaNotFound     DomainError = "media not found"
	ErrOrderNotFound     DomainError = "order not found"
	ErrPollAlreadyVoted  DomainError = "poll already voted"
	ErrReactionsNotFound DomainError = "reaction not found"
	ErrAlreadyFollowed   DomainError = "already followed"
	ErrVoiceNotFound     DomainError = "voice not found"
	ErrAudioNotFound     DomainError = "voice audio not found"
	ErrAlbumNotFound     DomainError = "album not found"

	// ErrConflict means that the record has changed since it was read.
	ErrConflict DomainError = "the record has changed meanwhile"

	ErrMalformedVoice  DomainError = "voices: malformed voice"
	ErrTooManyVoices   DomainError = "voices: too many attached: 10 is the maximum"
	ErrSponsoredVoices DomainError = "voices: not allowed in a sponsored tweet"
	ErrQuoteVoices     DomainError = "voices: not allowed in a quote"
	ErrOthersVoice     DomainError = "voices: attached voice belongs to another user"
	ErrUnfinishedVoice DomainError = "voices: attached voice is still being copied"
)
