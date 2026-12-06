// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"slices"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/oklog/ulid/v2"
)

// guestChats holds visitors' chats and messages in memory instead of the node,
// so nothing a visitor writes reaches the other user; each lives for guestTTL
// after its last message. Messages others send arrive at the node as usual.
type guestChats struct {
	mx    sync.Mutex
	now   func() time.Time
	chats []domain.Chat        // last active first
	sent  []domain.ChatMessage // newest first
}

func newGuestChats() *guestChats {
	return &guestChats{now: time.Now}
}

// live drops expired chats and messages; the caller holds mx.
func (g *guestChats) live() {
	cutoff := g.now().Add(-guestTTL)
	chats := g.chats[:0]
	for _, c := range g.chats {
		if c.UpdatedAt.After(cutoff) {
			chats = append(chats, c)
		}
	}
	g.chats = chats
	sent := g.sent[:0]
	for _, m := range g.sent {
		if m.CreatedAt.After(cutoff) {
			sent = append(sent, m)
		}
	}
	g.sent = sent
}

// chatId builds the id the node gives a chat between two users.
func chatId(ownerId, otherUserId string) (string, bool) {
	const ulidRandomPartOffset = 14
	if len(ownerId) <= ulidRandomPartOffset || len(otherUserId) <= ulidRandomPartOffset {
		return "", false
	}
	a, b := ownerId[ulidRandomPartOffset:], otherUserId[ulidRandomPartOffset:]
	if a > b {
		a, b = b, a
	}
	return a + ":" + b, true
}

func (g *guestChats) open(ev event.NewChatEvent) (domain.Chat, bool) {
	id, ok := chatId(ev.OwnerId, ev.OtherUserId)
	if !ok {
		return domain.Chat{}, false
	}
	if ev.ChatId != nil && *ev.ChatId != "" {
		id = *ev.ChatId
	}
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	for _, c := range g.chats {
		if c.Id == id {
			return c, true
		}
	}
	now := g.now()
	c := domain.Chat{Id: id, OwnerId: ev.OwnerId, OtherUserId: ev.OtherUserId, CreatedAt: now, UpdatedAt: now}
	g.touch(c)
	return c, true
}

// touch puts c first; the caller holds mx.
func (g *guestChats) touch(c domain.Chat) {
	chats := []domain.Chat{c}
	for _, other := range g.chats {
		if other.Id != c.Id {
			chats = append(chats, other)
		}
	}
	g.chats = chats[:min(len(chats), maxGuestItems)]
}

func (g *guestChats) add(m domain.ChatMessage) domain.ChatMessage {
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	m.Id = ulid.Make().String()
	m.CreatedAt = g.now()
	m.Status = ""
	g.sent = append([]domain.ChatMessage{m}, g.sent...)
	g.sent = g.sent[:min(len(g.sent), maxGuestItems)]

	c := domain.Chat{Id: m.ChatId, OwnerId: m.SenderId, OtherUserId: m.ReceiverId, CreatedAt: m.CreatedAt}
	for _, existing := range g.chats {
		if existing.Id == m.ChatId {
			c = existing
		}
	}
	c.LastMessage, c.UpdatedAt = m.Text, m.CreatedAt
	g.touch(c)
	return m
}

func (g *guestChats) list() []domain.Chat {
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	return append([]domain.Chat(nil), g.chats...)
}

func (g *guestChats) chat(id string) (domain.Chat, bool) {
	for _, c := range g.list() {
		if c.Id == id {
			return c, true
		}
	}
	return domain.Chat{}, false
}

func (g *guestChats) messages(chatId string) []domain.ChatMessage {
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	var out []domain.ChatMessage
	for _, m := range g.sent {
		if m.ChatId == chatId {
			out = append(out, m)
		}
	}
	return out
}

func (g *guestChats) message(chatId, id string) (domain.ChatMessage, bool) {
	for _, m := range g.messages(chatId) {
		if m.Id == id {
			return m, true
		}
	}
	return domain.ChatMessage{}, false
}

// removeChat deletes a visitors' chat with its messages.
func (g *guestChats) removeChat(id string) bool {
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	found := false
	chats := g.chats[:0]
	for _, c := range g.chats {
		if c.Id == id {
			found = true
			continue
		}
		chats = append(chats, c)
	}
	g.chats = chats
	sent := g.sent[:0]
	for _, m := range g.sent {
		if m.ChatId != id {
			sent = append(sent, m)
		}
	}
	g.sent = sent
	return found
}

func (g *guestChats) removeMessage(chatId, id string) bool {
	g.mx.Lock()
	defer g.mx.Unlock()
	g.live()
	for i, m := range g.sent {
		if m.ChatId == chatId && m.Id == id {
			g.sent = append(g.sent[:i], g.sent[i+1:]...)
			return true
		}
	}
	return false
}

// mergeChats lists visitors' chats first and the node's after, a chat in both
// once, with the visitors' last message when it is newer.
func mergeChats(own, stored []domain.Chat) []domain.Chat {
	out := append([]domain.Chat(nil), own...)
	for _, c := range stored {
		i := slices.IndexFunc(out, func(o domain.Chat) bool { return o.Id == c.Id })
		if i < 0 {
			out = append(out, c)
			continue
		}
		if c.UpdatedAt.After(out[i].UpdatedAt) {
			out[i].LastMessage, out[i].UpdatedAt = c.LastMessage, c.UpdatedAt
		}
		out[i].CreatedAt = c.CreatedAt
	}
	return out
}
