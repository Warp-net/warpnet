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

package handler

import (
	"errors"
	"regexp"
	"strings"

	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

// The last group tells a bridged handle (@name@host) from a Warpnet mention.
var quoteMentionRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_@/])@([\p{L}\p{N}_-]+)(@?)`)

type RetweetStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type RetweetedUserFetcher interface {
	GetBatch(retweetersIds ...string) (users []domain.User, err error)
	Get(userId string) (users domain.User, err error)
	Create(user domain.User) (domain.User, error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

type OwnerReTweetStorer interface {
	GetOwner() domain.Owner
}

type ReTweetsStorer interface {
	Get(userID, tweetID string) (tweet domain.Tweet, err error)
	IsBlocklisted(tweetId string) bool
	NewRetweet(tweet domain.Tweet, isTransitive bool) (_ domain.Tweet, err error)
	UnRetweet(retweetedByUserID, tweetId string, isTransitive bool) error
	RetweetsCount(tweetId string) (uint64, error)
	Retweeters(tweetId string, limit *uint64, cursor *string) (_ []string, cur string, err error)
}

type RetweetTimelineUpdater interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID, tweetID string) error
}

type RetweetFollowChecker interface {
	IsFollowing(ownerId, authorId string) bool
}

type RetweetNotifier interface {
	Add(not domain.Notification) error
}

type RetweetVoicesValidator interface {
	ValidateAttached(tweet domain.Tweet) error
}

func StreamNewReTweetHandler(
	userRepo RetweetedUserFetcher,
	tweetRepo ReTweetsStorer,
	timelineRepo RetweetTimelineUpdater,
	notifyRepo RetweetNotifier,
	streamer RetweetStreamer,
	voices RetweetVoicesValidator,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewRetweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		retweetEvent := pool.Get()
		defer pool.Release(retweetEvent)
		err := json.Unmarshal(buf, retweetEvent)
		if err != nil {
			return nil, err
		}
		if retweetEvent.RetweetedBy == nil {
			return nil, warpnet.WarpError("retweeted by unknown")
		}
		if retweetEvent.Id == "" {
			return nil, warpnet.WarpError("empty retweet id")
		}

		retweeter, err := authorship.VerifyActor(userRepo, streamer, s, *retweetEvent.RetweetedBy)
		if err != nil {
			return nil, err
		}

		ownNodeInfo := streamer.NodeInfo()
		ownerId := ownNodeInfo.OwnerId
		isOwnerRetweeter := ownerId == *retweetEvent.RetweetedBy

		// A quote is a regular tweet authored by the retweeter that
		// references another tweet through QuotedTweetId / QuotedUserId.
		// For plain retweets the wire's UserId is the source author; for
		// quotes it's the retweeter (the comment author), and the source
		// author lives in QuotedUserId. Pick the right id for routing /
		// notification accordingly.
		isQuote := retweetEvent.QuotedTweetId != nil && *retweetEvent.QuotedTweetId != ""
		sourceAuthorId := retweetEvent.UserId
		if isQuote && retweetEvent.QuotedUserId != nil && *retweetEvent.QuotedUserId != "" {
			sourceAuthorId = *retweetEvent.QuotedUserId
		}
		sourceTweetId := strings.TrimPrefix(retweetEvent.Id, domain.RetweetPrefix)

		passedOnId := sourceTweetId
		if isQuote {
			passedOnId = strings.TrimPrefix(*retweetEvent.QuotedTweetId, domain.RetweetPrefix)
		}
		if tweetRepo.IsBlocklisted(passedOnId) {
			return nil, warpnet.WarpError("tweet is moderated")
		}

		// A reply is stored under its parent, so only a root tweet missing from
		// the owner's partition is a deleted one. The parent id only identifies
		// the source: the retweet itself is not a reply.
		parentId := retweetEvent.ParentId
		retweetEvent.ParentId = nil
		isReply := parentId != nil && *parentId != "" && *parentId != sourceTweetId
		isOwnRootSource := !isQuote && !isReply && retweetEvent.UserId == ownerId

		source, err := tweetRepo.Get(retweetEvent.UserId, sourceTweetId)
		if isOwnRootSource && errors.Is(err, database.ErrTweetNotFound) {
			return nil, err
		}
		if err == nil && source.IsSponsored() {
			retweetEvent.Price = source.Price
		}
		// A Fediverse boost names only the source, and not every client names
		// its media, so echo what is missing.
		if err == nil && !isQuote {
			if retweetEvent.Text == "" {
				retweetEvent.Text = source.Text
				retweetEvent.Username = source.Username
			}
			if len(retweetEvent.ImageKeys) == 0 && retweetEvent.VideoKey == nil {
				retweetEvent.ImageKeys = source.ImageKeys
				retweetEvent.VideoKey = source.VideoKey
			}
			if len(retweetEvent.Voices) == 0 {
				retweetEvent.Voices = source.Voices
			}
		}
		if err := voices.ValidateAttached(*retweetEvent); err != nil {
			return nil, err
		}
		*retweetEvent = retweetEvent.Teaser()

		// The network-wide (CRDT) retweet counter is bumped only on the
		// retweeter's own node, so a retweet stored on both the retweeter's and
		// the source author's node is counted once.
		retweet, err := tweetRepo.NewRetweet(*retweetEvent, isOwnerRetweeter)
		if err != nil {
			log.Errorf("retweet handler failed: %v", err)
			return nil, err
		}

		if isQuote {
			sourceTweetId = *retweetEvent.QuotedTweetId
			if isOwnerRetweeter {
				go notifyMentionedInQuote(userRepo, streamer, retweet, sourceAuthorId)
			}
		}

		if isOwnerRetweeter {
			// owner retweeted it
			if err = timelineRepo.AddTweetToTimeline(ownerId, retweet); err != nil {
				log.Infof("fail adding retweet to timeline: %v", err)
			}
		}

		// The source may have been deleted from another device meanwhile.
		var sourceErr error
		if isOwnerRetweeter && isOwnRootSource {
			_, sourceErr = tweetRepo.Get(ownerId, sourceTweetId)
		}
		if errors.Is(sourceErr, database.ErrTweetNotFound) {
			if err := tweetRepo.UnRetweet(ownerId, sourceTweetId, true); err != nil && !errors.Is(err, database.ErrTweetNotFound) {
				log.Errorf("retweet handler: unwinding retweet of a deleted tweet: %v", err)
			}
			if err := timelineRepo.DeleteTweetFromTimeline(ownerId, retweet.Id); err != nil {
				log.Errorf("retweet handler: timeline delete: %v", err)
			}
			return nil, sourceErr
		}

		isOwnTweetRetweet := ownerId == sourceAuthorId // my own tweet retweet
		if isOwnTweetRetweet {                         //nolint:nestif
			if !isOwnerRetweeter {
				notifyUsername := retweeter.Username
				notifyText := notifyUsername + " retweeted your tweet"
				if isQuote {
					notifyText = notifyUsername + " quoted your tweet"
				}
				if err := notifyRepo.Add(domain.Notification{
					Type:        domain.NotificationRetweetType,
					Text:        notifyText,
					RecepientId: ownerId,
					ActorId:     *retweetEvent.RetweetedBy,
					TweetId:     sourceTweetId,
				}); err != nil {
					log.Errorf("retweet handler: adding notification: %v", err)
				}
			}
			return retweet, nil
		}

		tweetOwner, err := userRepo.Get(sourceAuthorId)
		if errors.Is(err, database.ErrUserNotFound) {
			return retweet, nil
		}
		if err != nil {
			return nil, err
		}

		if tweetOwner.NodeId == "" || ownNodeInfo.ID.String() == tweetOwner.NodeId {
			return retweet, nil
		}

		forwarded := event.NewRetweetEvent(retweet)
		forwarded.ParentId = parentId // the author's node looks the source up too

		go forwardToTweetOwner(streamer, tweetOwner.NodeId, event.PUBLIC_POST_RETWEET, forwarded)

		return retweet, nil
	}
}

func StreamUnretweetHandler(
	tweetRepo ReTweetsStorer,
	userRepo RetweetedUserFetcher,
	timelineRepo RetweetTimelineUpdater,
	streamer RetweetStreamer,
	followRepo RetweetFollowChecker,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.UnretweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		if ev.RetweeterId == "" {
			return nil, warpnet.WarpError("empty retweeter id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("empty tweet id")
		}

		if _, err := authorship.VerifyActor(userRepo, streamer, s, ev.RetweeterId); err != nil {
			return nil, err
		}

		retweetedBy := ev.RetweeterId
		tweetId := strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)

		tweet, err := tweetRepo.Get(retweetedBy, tweetId)
		if err != nil {
			return nil, err
		}
		ownNodeInfo := streamer.NodeInfo()
		ownerId := ownNodeInfo.OwnerId
		// Mirror the retweet path: only the retweeter's own node adjusts the
		// network-wide (CRDT) counter.
		err = tweetRepo.UnRetweet(retweetedBy, tweetId, retweetedBy == ownerId)
		if err != nil {
			log.Errorf("unretweet handler failed: %v", err)
			return nil, err
		}

		if retweetedBy == ownerId {
			retweetId := tweetId
			if tweet.UserId == retweetedBy {
				retweetId = domain.RetweetPrefix + tweetId
			}
			if err = timelineRepo.DeleteTweetFromTimeline(ownerId, retweetId); err != nil {
				log.Infof("fail deleting retweet from timeline: %v", err)
			}
		}

		// The retweet took the place of the followee's own tweet.
		if retweetedBy == ownerId && followRepo.IsFollowing(ownerId, tweet.UserId) {
			source, err := tweetRepo.Get(tweet.UserId, tweetId)
			if err == nil {
				err = timelineRepo.AddTweetToTimeline(ownerId, source)
			}
			if err != nil {
				log.Infof("fail returning tweet to timeline: %v", err)
			}
		}

		isOwnTweetUnretweet := tweet.UserId == ownerId
		if isOwnTweetUnretweet {
			// tweet belongs to owner, unretweet themself
			return event.Accepted, nil
		}

		tweetOwner, err := userRepo.Get(tweet.UserId)
		if errors.Is(err, database.ErrUserNotFound) {
			return event.Accepted, nil
		}
		if err != nil {
			return nil, err
		}

		if ownNodeInfo.ID.String() == tweetOwner.NodeId {
			return event.Accepted, nil
		}

		go forwardToTweetOwner(streamer, tweetOwner.NodeId, event.PUBLIC_POST_UNRETWEET, *ev)

		return event.Accepted, nil
	}
}

// forwardToTweetOwner runs after the local change, which stands whatever the
// owner's node answers; the outbox redelivers to an offline node, so the
// retweeter never waits for the dial.
func forwardToTweetOwner(streamer RetweetStreamer, nodeId string, route stream.WarpRoute, body any) {
	resp, err := streamer.GenericStream(nodeId, route, body)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return
	}
	if err != nil {
		log.Errorf("%s: forward to %s: %v", route, nodeId, err)
		return
	}
	if strings.TrimSpace(string(resp)) == event.Accepted {
		return
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(resp, &possibleError); possibleError.Message != "" {
		log.Errorf("%s: forward to %s: %s", route, nodeId, possibleError.Message)
	}
}

// notifyMentionedInQuote tells the nodes of the users the owner's quote
// mentions. notifiedId is the quoted author, whom the quote notifies anyway.
func notifyMentionedInQuote(userRepo RetweetedUserFetcher, streamer RetweetStreamer, quote domain.Tweet, notifiedId string) {
	ownNodeInfo := streamer.NodeInfo()
	ev := event.MentionEvent{UserId: quote.UserId, TweetId: quote.Id}
	if quote.ParentId != nil {
		ev.ParentId = *quote.ParentId
	}

	for _, user := range listMentionedInQuote(userRepo, quote.Text) {
		if user.Id == ownNodeInfo.OwnerId || user.Id == notifiedId {
			continue
		}
		if user.NodeId == "" || user.NodeId == ownNodeInfo.ID.String() {
			continue
		}
		if bridge.IsBridged(user.Network) || user.NodeId == bridge.GatewayNodeID() {
			continue
		}
		forwardToTweetOwner(streamer, user.NodeId, event.PUBLIC_POST_MENTION, ev)
	}
}

// listMentionedInQuote resolves what follows an @: a user id, which the mobile
// clients insert, or a username. Usernames are not unique, so one may stand
// for several users.
func listMentionedInQuote(userRepo RetweetedUserFetcher, text string) []domain.User {
	var (
		users []domain.User
		seen  = make(map[string]struct{})
	)
	for _, match := range quoteMentionRe.FindAllStringSubmatch(text, -1) {
		name, isBridgedHandle := match[1], match[2] != ""
		if _, ok := seen[strings.ToLower(name)]; ok || isBridgedHandle {
			continue
		}
		seen[strings.ToLower(name)] = struct{}{}

		found, err := findMentionedInQuote(userRepo, name)
		if err != nil {
			log.Errorf("mention: looking %s up: %v", name, err)
			continue
		}
		for _, user := range found {
			key := "id:" + user.Id
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			users = append(users, user)
		}
	}
	return users
}

func findMentionedInQuote(userRepo RetweetedUserFetcher, name string) ([]domain.User, error) {
	user, err := userRepo.Get(name)
	if err == nil {
		return []domain.User{user}, nil
	}
	if !errors.Is(err, database.ErrUserNotFound) {
		return nil, err
	}

	var (
		found  []domain.User
		cursor string
	)
	for {
		page, next, err := userRepo.Search(name, nil, &cursor)
		if err != nil {
			return nil, err
		}
		for _, user := range page {
			if strings.EqualFold(user.Username, name) {
				found = append(found, user)
			}
		}
		if len(page) == 0 || next == "" || next == event.EndCursor {
			return found, nil
		}
		cursor = next
	}
}
