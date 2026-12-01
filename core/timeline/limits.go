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

// Quotas keep followees from flooding the timeline. Each is a leaky bucket:
// up to N at once, then one more every day/N.
const (
	day                  = 24 * time.Hour
	outgoingPerDay       = 30
	perRecommenderPerDay = 5
	incomingPerDay       = 30
	// maxRecommendedAge drops tweets that would land past where anyone scrolls.
	maxRecommendedAge = 3 * day

	cacheSize   = 10_000
	outgoingKey = "out"
	incomingKey = "in"
)

type quotas struct {
	outgoing, perRecommender, incoming int
	maxAge                             time.Duration
}

type limiter struct {
	mu      sync.Mutex
	quotas  quotas
	buckets *lru.Cache[string, *ratelimit.Bucket]
	sent    *lru.Cache[string, struct{}]
	seen    *lru.Cache[string, struct{}]
}

func newLimiter() *limiter {
	buckets, _ := lru.New[string, *ratelimit.Bucket](cacheSize)
	sent, _ := lru.New[string, struct{}](cacheSize)
	seen, _ := lru.New[string, struct{}](cacheSize)
	return &limiter{
		quotas: quotas{
			outgoing:       outgoingPerDay,
			perRecommender: perRecommenderPerDay,
			incoming:       incomingPerDay,
			maxAge:         maxRecommendedAge,
		},
		buckets: buckets,
		sent:    sent,
		seen:    seen,
	}
}

func (l *limiter) allow(key string, perDay int) bool {
	b, ok := l.buckets.Get(key)
	if !ok {
		b = ratelimit.NewBucket(ratelimit.Limit{Burst: int64(perDay), Interval: day / time.Duration(perDay)})
		l.buckets.Add(key, b)
	}
	return b.Allow()
}

// allowOutgoing recommends a tweet once, however often it is liked again.
func (l *limiter) allowOutgoing(tweetId string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.sent.Contains(tweetId) || !l.allow(outgoingKey, l.quotas.outgoing) {
		return false
	}
	l.sent.Add(tweetId, struct{}{})
	return true
}

// allowIncoming is spent before the fetch, so it bounds the load on the
// author's node too. A tweet several followees recommend is taken once.
func (l *limiter) allowIncoming(recommenderId, tweetId string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.seen.Contains(tweetId) {
		return false
	}
	if !l.allow(incomingKey+"|"+recommenderId, l.quotas.perRecommender) || !l.allow(incomingKey, l.quotas.incoming) {
		return false
	}
	l.seen.Add(tweetId, struct{}{})
	return true
}
