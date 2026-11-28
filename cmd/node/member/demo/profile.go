// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"sync"
	"time"

	"github.com/Warp-net/warpnet/domain"
)

// guestProfile holds the last profile edit made on the demo in memory, like
// guestTweets: visitors see it for guestTweetTTL, the node and other nodes
// never do.
type guestProfile struct {
	mx   sync.Mutex
	now  func() time.Time
	edit domain.User
	at   time.Time
}

func newGuestProfile() *guestProfile {
	return &guestProfile{now: time.Now}
}

// live reports whether the edit has not expired; the caller holds mx.
func (p *guestProfile) live() bool {
	return !p.at.IsZero() && p.at.After(p.now().Add(-guestTweetTTL))
}

func (p *guestProfile) set(ev domain.User) domain.User {
	p.mx.Lock()
	defer p.mx.Unlock()
	if !p.live() {
		p.edit = domain.User{}
	}
	p.at = p.now()
	p.edit = merge(p.edit, ev)
	return p.edit
}

func (p *guestProfile) apply(u domain.User) domain.User {
	p.mx.Lock()
	defer p.mx.Unlock()
	if !p.live() {
		return u
	}
	return merge(u, p.edit)
}

// merge copies the fields a profile edit shows over u.
func merge(u, edit domain.User) domain.User {
	if edit.Username != "" {
		u.Username = edit.Username
	}
	if edit.AvatarKey != "" {
		u.AvatarKey = edit.AvatarKey
	}
	if edit.BackgroundImageKey != "" {
		u.BackgroundImageKey = edit.BackgroundImageKey
	}
	if edit.Website != nil {
		u.Website = edit.Website
	}
	if edit.Birthdate != "" {
		u.Birthdate = edit.Birthdate
	}
	if edit.IsBioCleared || edit.Bio != "" {
		u.Bio, u.IsBioCleared = edit.Bio, edit.IsBioCleared
	}
	return u
}
