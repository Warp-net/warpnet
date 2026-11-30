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

package timeline

import (
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
	lru "github.com/hashicorp/golang-lru/v2"
)

const (
	day = 24 * time.Hour

	DefaultOutgoingPerDay       = 30
	DefaultPerRecommenderPerDay = 5
	DefaultIncomingPerDay       = 30
	DefaultMaxTweetAge          = 3 * day

	seenTweetsSize = 10_000
	bucketsSize    = 4096
	outgoingKey    = "out"
	incomingKey    = "in"
)

// Limits keep followees from flooding the feed with what they like. Each
// quota is a leaky bucket: up to N at once, then one more every day/N.
type Limits struct {
	// OutgoingPerDay caps what this node announces to its own followers.
	OutgoingPerDay int
	// PerRecommenderPerDay caps what one followee may put in the feed.
	PerRecommenderPerDay int
	// IncomingPerDay caps recommendations in the feed from all followees.
	IncomingPerDay int
	// MaxTweetAge drops old tweets: they would land deep in the feed, past
	// where anyone scrolls, and still spend the quota.
	MaxTweetAge time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.OutgoingPerDay <= 0 {
		l.OutgoingPerDay = DefaultOutgoingPerDay
	}
	if l.PerRecommenderPerDay <= 0 {
		l.PerRecommenderPerDay = DefaultPerRecommenderPerDay
	}
	if l.IncomingPerDay <= 0 {
		l.IncomingPerDay = DefaultIncomingPerDay
	}
	if l.MaxTweetAge <= 0 {
		l.MaxTweetAge = DefaultMaxTweetAge
	}
	return l
}

func perDay(n int) ratelimit.Limit {
	return ratelimit.Limit{Burst: int64(n), Interval: day / time.Duration(n)}
}

type limiter struct {
	mx      sync.Mutex
	limits  Limits
	buckets *ratelimit.Buckets
	sent    *lru.Cache[string, struct{}]
	seen    *lru.Cache[string, struct{}]
}

func newLimiter(l Limits) *limiter {
	sent, _ := lru.New[string, struct{}](seenTweetsSize)
	seen, _ := lru.New[string, struct{}](seenTweetsSize)
	return &limiter{
		limits:  l,
		buckets: ratelimit.NewBuckets(bucketsSize, day),
		sent:    sent,
		seen:    seen,
	}
}

// allowOutgoing announces a tweet once, however often the owner likes,
// unlikes and likes it again.
func (l *limiter) allowOutgoing(tweetId string) bool {
	l.mx.Lock()
	defer l.mx.Unlock()

	if l.sent.Contains(tweetId) {
		return false
	}
	if !l.buckets.Allow(outgoingKey, perDay(l.limits.OutgoingPerDay)) {
		return false
	}
	l.sent.Add(tweetId, struct{}{})
	return true
}

// allowIncoming spends the quota before the tweet is fetched, so a followee
// cannot make this node fetch more than the quota either. A tweet several
// followees recommend is taken once.
func (l *limiter) allowIncoming(recommenderId, tweetId string) bool {
	l.mx.Lock()
	defer l.mx.Unlock()

	if l.seen.Contains(tweetId) {
		return false
	}
	if !l.buckets.Allow(incomingKey+"|"+recommenderId, perDay(l.limits.PerRecommenderPerDay)) {
		return false
	}
	if !l.buckets.Allow(incomingKey, perDay(l.limits.IncomingPerDay)) {
		return false
	}
	l.seen.Add(tweetId, struct{}{})
	return true
}

func (l *limiter) close() {
	l.buckets.Close()
}
