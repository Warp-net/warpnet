// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"strings"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/oklog/ulid/v2"
)

const (
	guestTTL         = time.Hour // how long what visitors write is kept
	maxGuestItems    = 200       // tweets, chats and messages each
	tweetBytesLimit  = 2048      // the node's own limit for a tweet's text
	messageRuneLimit = 5000      // the node's own limit for a chat message
)

// guestTweets holds visitors' tweets and replies in memory instead of the
// node, so they are never stored, sent to followers or forwarded to other
// networks; each lives for guestTTL.
type guestTweets struct {
	mx     sync.Mutex
	now    func() time.Time
	tweets []domain.Tweet // newest first
}

func newGuestTweets() *guestTweets {
	return &guestTweets{now: time.Now}
}

func (g *guestTweets) add(t domain.Tweet) domain.Tweet {
	g.mx.Lock()
	defer g.mx.Unlock()
	t.Id = ulid.Make().String()
	t.CreatedAt = g.now()
	if t.ParentId != nil {
		parent := strings.TrimPrefix(*t.ParentId, domain.RetweetPrefix)
		t.ParentId = &parent
		t.RootId = strings.TrimPrefix(t.RootId, domain.RetweetPrefix)
	}
	g.tweets = append([]domain.Tweet{t}, g.live()...)
	if len(g.tweets) > maxGuestItems {
		g.tweets = g.tweets[:maxGuestItems]
	}
	return t
}

// live drops expired tweets; the caller holds mx.
func (g *guestTweets) live() []domain.Tweet {
	cutoff := g.now().Add(-guestTTL)
	kept := g.tweets[:0]
	for _, t := range g.tweets {
		if t.CreatedAt.After(cutoff) {
			kept = append(kept, t)
		}
	}
	g.tweets = kept
	return kept
}

func (g *guestTweets) filter(keep func(domain.Tweet) bool) []domain.Tweet {
	g.mx.Lock()
	defer g.mx.Unlock()
	var out []domain.Tweet
	for _, t := range g.live() {
		if keep(t) {
			out = append(out, t)
		}
	}
	return out
}

// roots are the user's tweets (not replies), newest first.
func (g *guestTweets) roots(userId string) []domain.Tweet {
	return g.filter(func(t domain.Tweet) bool { return !t.IsReply() && (userId == "" || t.UserId == userId) })
}

func (g *guestTweets) replies(parentId string) []domain.Tweet {
	parentId = strings.TrimPrefix(parentId, domain.RetweetPrefix)
	return g.filter(func(t domain.Tweet) bool { return t.IsReply() && *t.ParentId == parentId })
}

func (g *guestTweets) get(id string) (domain.Tweet, bool) {
	id = strings.TrimPrefix(id, domain.RetweetPrefix)
	found := g.filter(func(t domain.Tweet) bool { return t.Id == id })
	if len(found) == 0 {
		return domain.Tweet{}, false
	}
	return found[0], true
}

func (g *guestTweets) edit(id, text string) (domain.Tweet, bool) {
	g.mx.Lock()
	defer g.mx.Unlock()
	id = strings.TrimPrefix(id, domain.RetweetPrefix)
	for i, t := range g.live() {
		if t.Id == id {
			now := g.now()
			g.tweets[i].Text = text
			g.tweets[i].UpdatedAt = &now
			return g.tweets[i], true
		}
	}
	return domain.Tweet{}, false
}

// remove deletes a guest's tweet together with the replies under it.
func (g *guestTweets) remove(id string) bool {
	g.mx.Lock()
	defer g.mx.Unlock()
	id = strings.TrimPrefix(id, domain.RetweetPrefix)
	found := false
	kept := g.live()[:0]
	for _, t := range g.tweets {
		switch {
		case t.Id == id:
			found = true
		case t.IsReply() && *t.ParentId == id:
		default:
			kept = append(kept, t)
		}
	}
	g.tweets = kept
	return found
}
