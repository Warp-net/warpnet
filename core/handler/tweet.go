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
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Warp-net/warpnet/core/authorship"
	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/wallet"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/errgroup"
)

const tweetByteLimit = 2048

// sponsoredPriceLimit is 1 000 000 USDT in token base units.
const sponsoredPriceLimit = 1_000_000_000_000

// The last group tells a bridged handle (@name@host) from a Warpnet mention.
var tweetMentionRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}_@/])@([\p{L}\p{N}_-]+)(@?)`)

type TweetUserFetcher interface {
	Get(userId string) (user domain.User, err error)
	Create(user domain.User) (domain.User, error)
	Search(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

type TweetVoicesValidator interface {
	ValidateAttached(tweet domain.Tweet) error
}

type TweetRecommender interface {
	ShareTweet(reason domain.RecommendationReason, authorId, tweetId string) error
}

type TweetStreamer interface {
	GenericStream(nodeId string, path stream.WarpRoute, data any) (_ []byte, err error)
	NodeInfo() warpnet.NodeInfo
}

type OwnerTweetStorer interface {
	GetOwner() domain.Owner
	PrivateKey() ed25519.PrivateKey
}

type TweetBroadcaster interface {
	PublishUpdateToFollowers(ownerId, dest string, bt []byte) (err error)
}

type TweetImageFetcher interface {
	GetImage(userId, key string) (domain.Base64Image, error)
}

type TweetImageHashStorer interface {
	SetImageHashes(h domain.TweetImageHashes) error
}

type TweetsStorer interface {
	TweetsCount(userId string) (uint64, error)
	GetViewsCount(tweetId string) (uint64, error)
	IsBlocklisted(tweetId string) bool
	Blocklist(tweetId string) error
	Get(userID, tweetID string) (tweet domain.Tweet, err error)
	List(string, *uint64, *string) ([]domain.Tweet, string, error)
	Create(_ string, tweet domain.Tweet) (domain.Tweet, error)
	Delete(userID, tweetID string) error
	UnRetweet(retweetedByUserID, tweetId string, isTransitive bool) error
	Retweeters(tweetId string, limit *uint64, cursor *string) (_ []string, cur string, err error)
	CreateWithTTL(userId string, tweet domain.Tweet, duration time.Duration) (domain.Tweet, error)
	Update(tweet domain.Tweet) error
	UpdateReply(parentID string, reply domain.Tweet) error
	Pin(userId, tweetId string) (domain.Tweet, error)
	Unpin(userId, tweetId string) (domain.Tweet, error)
	AppendEdit(edit domain.TweetEdit) (domain.TweetEdit, error)
	AddReply(reply domain.Tweet, isTransitive bool) (domain.Tweet, error)
	GetReply(parentID, replyID string) (domain.Tweet, error)
	DeleteReply(parentID, replyID string, isTransitive bool) (domain.Tweet, error)
	GetReplies(parentID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
	RepliesCount(tweetId string) (uint64, error)
}

type UserRepliesStorer interface {
	GetUserReplies(userID string, limit *uint64, cursor *string) ([]domain.Tweet, string, error)
}

type TimelineUpdater interface {
	AddTweetToTimeline(userId string, tweet domain.Tweet) error
	DeleteTweetFromTimeline(userID, tweetID string) error
}

// TweetFollowChecker reports whether ownerId follows authorId. The new-tweet
// handler uses it to keep unsolicited tweets out of the local timeline: a
// tweet is only accepted when the owner authored it or follows its author.
type TweetFollowChecker interface {
	IsFollowing(ownerId, authorId string) bool
}

type TweetNotifier interface {
	Add(not domain.Notification) error
}

type TweetMediaDeleter interface {
	DeleteImage(userId, key string) error
	DeleteVideo(userId, key string) error
}

type TweetPeersRatings interface {
	IsMediaAllowed(peerID warpnet.WarpPeerID) bool
}

func StreamNewTweetHandler(
	broadcaster TweetBroadcaster,
	authRepo OwnerTweetStorer,
	tweetRepo TweetsStorer,
	timelineRepo TimelineUpdater,
	followRepo TweetFollowChecker,
	userRepo TweetUserFetcher,
	notifyRepo TweetNotifier,
	streamer TweetStreamer,
	recommender TweetRecommender,
	voices TweetVoicesValidator,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		// check any incoming tweets
		if ev.Moderation != nil && !ev.Moderation.IsOk {
			return nil, tweetRepo.Blocklist(ev.Id)
		}

		if ev.IsSponsored() {
			return nil, warpnet.WarpError("tweet: a priced tweet goes through the sponsored route")
		}

		if err := validateTweetEvent(*ev); err != nil {
			return nil, err
		}
		if err := voices.ValidateAttached(*ev); err != nil {
			return nil, err
		}

		// A reply is a tweet with a parent: it lives inside its thread, not
		// in the timeline, so it never reaches the follower-broadcast path.
		if ev.IsReply() {
			reply, err := handleNewReply(*ev, tweetRepo, userRepo, notifyRepo, streamer)
			if err == nil {
				recommendReplied(recommender, authRepo.GetOwner().UserId, *ev)
			}
			return reply, err
		}

		owner := authRepo.GetOwner()

		// A tweet only belongs in this node's timeline if the owner wrote
		// it (local authoring) or follows its author (delivered through the
		// owner's own gossip subscription). Any other inbound NewTweetEvent
		// is an unsolicited direct push from a peer we don't follow — drop
		// it so it can't be injected into the Home feed. Ack so the sender
		// doesn't treat it as a transport failure and retry.
		isMyOwnTweet := owner.UserId == ev.UserId
		if !isMyOwnTweet && (followRepo == nil || !followRepo.IsFollowing(owner.UserId, ev.UserId)) {
			return event.Accepted, nil
		}

		tweet, err := addTweet(broadcaster, authRepo, tweetRepo, timelineRepo, *ev)
		if err == nil && isMyOwnTweet {
			go notifyMentioned(userRepo, streamer, tweet, "")
		}
		return tweet, err
	}
}

// recommendReplied recommends only a thread root: a deeper parent is a reply.
func recommendReplied(recommender TweetRecommender, ownerId string, reply domain.Tweet) {
	if recommender == nil || reply.UserId != ownerId || reply.ParentUserId == nil {
		return
	}
	parentId := strings.TrimPrefix(*reply.ParentId, domain.RetweetPrefix)
	rootId := strings.TrimPrefix(reply.RootId, domain.RetweetPrefix)
	if rootId != "" && rootId != parentId {
		return
	}
	if err := recommender.ShareTweet(domain.RecommendationReply, *reply.ParentUserId, parentId); err != nil {
		log.Errorf("new tweet handler: sharing replied tweet: %v", err)
	}
}

type SellerWallet interface {
	IsEnabled() bool
}

func StreamNewSponsoredTweetHandler(
	broadcaster TweetBroadcaster,
	authRepo OwnerTweetStorer,
	tweetRepo TweetsStorer,
	timelineRepo TimelineUpdater,
	mediaRepo TweetImageFetcher,
	copyRepo TweetImageHashStorer,
	seller SellerWallet,
	voices TweetVoicesValidator,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewTweetEvent]()
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		if !seller.IsEnabled() {
			return nil, wallet.ErrTurnedOff
		}
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if err := validateTweetEvent(*ev); err != nil {
			return nil, err
		}
		if err := voices.ValidateAttached(*ev); err != nil {
			return nil, err
		}
		if !ev.IsSponsored() {
			return nil, warpnet.WarpError("sponsored tweet: empty price")
		}
		if ev.Text == "" {
			return nil, warpnet.WarpError("empty tweet text")
		}
		if ev.IsReply() {
			return nil, warpnet.WarpError("sponsored tweet: a reply cannot be sponsored")
		}

		owner := authRepo.GetOwner()
		if ev.UserId != owner.UserId {
			return nil, warpnet.WarpError("sponsored tweet: only the owner publishes one")
		}
		hashes, err := hashTweetImages(mediaRepo, owner.UserId, ev.ImageKeys)
		if err != nil {
			return nil, fmt.Errorf("sponsored tweet: hashing images: %w", err)
		}
		ev.ImageHashes = hashes
		tweet, err := addTweet(broadcaster, authRepo, tweetRepo, timelineRepo, *ev)
		if err != nil || len(hashes) == 0 {
			return tweet, err
		}
		if err := copyRepo.SetImageHashes(domain.TweetImageHashes{UserId: owner.UserId, TweetId: tweet.Id, Hashes: hashes}); err != nil {
			log.Errorf("sponsored tweet: storing image hashes of %s: %v", tweet.Id, err)
		}
		return tweet, nil
	}
}

func addTweet(
	broadcaster TweetBroadcaster,
	authRepo OwnerTweetStorer,
	tweetRepo TweetsStorer,
	timelineRepo TimelineUpdater,
	ev domain.Tweet,
) (domain.Tweet, error) {
	owner := authRepo.GetOwner()
	tweet, err := tweetRepo.Create(ev.UserId, ev)
	if err != nil {
		return tweet, err
	}

	if tweet.Id == "" {
		return tweet, warpnet.WarpError("tweet handler: empty tweet id")
	}
	if err = timelineRepo.AddTweetToTimeline(owner.UserId, tweet); err != nil {
		log.Infof("fail adding tweet to timeline: %v", err)
	}

	if owner.UserId != tweet.UserId {
		return tweet, nil
	}

	teaser := tweet.Teaser()
	teaser = signOwnTweet(authRepo, teaser)
	respTweetEvent := event.NewTweetEvent{
		CreatedAt:    teaser.CreatedAt,
		Id:           teaser.Id,
		ParentId:     teaser.ParentId,
		RootId:       teaser.RootId,
		Text:         teaser.Text,
		UserId:       teaser.UserId,
		Username:     teaser.Username,
		ImageKeys:    teaser.ImageKeys,
		ImageHashes:  teaser.ImageHashes,
		VideoKey:     teaser.VideoKey,
		Voices:       teaser.Voices,
		Poll:         teaser.Poll,
		Price:        teaser.Price,
		SignedRecord: teaser.SignedRecord,
	}
	bt, _ := json.Marshal(respTweetEvent)
	if err := broadcaster.PublishUpdateToFollowers(owner.UserId, event.PUBLIC_POST_TIMELINE, bt); err != nil {
		log.Errorf("broadcaster publish owner tweet update: %v", err)
	}
	return tweet, nil
}

func validateTweetEvent(ev event.NewTweetEvent) error {
	if ev.UserId == "" {
		return warpnet.WarpError("empty user id")
	}
	if ev.Text == "" && !ev.IsSponsored() && len(ev.Voices) == 0 {
		return warpnet.WarpError("empty tweet text")
	}
	if len(ev.Text) > tweetByteLimit {
		return warpnet.WarpError("tweet text is too long")
	}
	if ev.IsSponsored() {
		if !ev.Price.IsPositive() {
			return warpnet.WarpError("sponsored tweet: price must be positive")
		}
		if ev.Price.Units.Cmp(big.NewInt(sponsoredPriceLimit)) > 0 {
			return warpnet.WarpError("sponsored tweet: price is above 1000000 USDT")
		}
		if ev.Poll != nil {
			return warpnet.WarpError("sponsored tweet: poll is not allowed")
		}
	}
	return validatePoll(ev.Poll)
}

const (
	pollMinOptions      = 2
	pollMaxOptions      = 4
	pollOptionRuneLimit = 25
)

func validatePoll(p *domain.Poll) error {
	if p == nil {
		return nil
	}
	if len(p.Options) < pollMinOptions {
		return warpnet.WarpError("poll: too few options")
	}
	if len(p.Options) > pollMaxOptions {
		return warpnet.WarpError("poll: too many options")
	}
	if p.ExpiresAt.IsZero() {
		return warpnet.WarpError("poll: empty expiration time")
	}
	for _, opt := range p.Options {
		if strings.TrimSpace(opt) == "" {
			return warpnet.WarpError("poll: empty option")
		}
		if utf8.RuneCountInString(opt) > pollOptionRuneLimit {
			return warpnet.WarpError("poll: option is too long")
		}
	}
	return nil
}

const (
	ErrNotAReply     = warpnet.WarpError("reply: tweet has no parent")
	ErrForeignThread = warpnet.WarpError("reply: parent tweet does not live on this node")
	ErrForeignReply  = warpnet.WarpError("reply: not the owner's reply or thread")
)

func StreamNewReplyHandler(
	tweetRepo TweetsStorer,
	userRepo TweetUserFetcher,
	notifyRepo TweetNotifier,
	streamer TweetStreamer,
	ratings TweetPeersRatings,
	voices TweetVoicesValidator,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.NewTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}

		if _, err := authorship.VerifyActor(userRepo, streamer, s, ev.UserId); err != nil {
			return nil, err
		}

		if ev.Moderation != nil && !ev.Moderation.IsOk {
			return nil, tweetRepo.Blocklist(ev.Id)
		}
		if err := validateTweetEvent(*ev); err != nil {
			return nil, err
		}
		if err := voices.ValidateAttached(*ev); err != nil {
			return nil, err
		}
		if !ev.IsReply() {
			return nil, ErrNotAReply
		}
		if ev.IsSponsored() {
			return nil, warpnet.WarpError("sponsored tweet: a reply cannot be sponsored")
		}
		if ev.ParentUserId == nil || *ev.ParentUserId == "" {
			return nil, ErrForeignThread
		}

		ownNodeInfo := streamer.NodeInfo()
		if *ev.ParentUserId != ownNodeInfo.OwnerId {
			parentUser, err := userRepo.Get(*ev.ParentUserId)
			if err != nil && !errors.Is(err, database.ErrUserNotFound) {
				return nil, err
			}
			if parentUser.NodeId == "" || parentUser.NodeId != ownNodeInfo.ID.String() {
				return nil, ErrForeignThread
			}
		}
		if !ratings.IsMediaAllowed(s.Conn().RemotePeer()) {
			ev.ImageKeys = nil
			ev.VideoKey = nil
			if ev.Text == "" && len(ev.Voices) > 0 {
				return nil, warpnet.WarpError("reply: voices are not accepted from a node with a low rating")
			}
			ev.Voices = nil
		}

		return handleNewReply(*ev, tweetRepo, userRepo, notifyRepo, streamer)
	}
}

// handleNewReply stores a reply in its thread, notifies the parent tweet's
// author when it lives here, and forwards the reply to the parent author's
// node otherwise so the thread stays consistent across peers.
func handleNewReply(
	ev domain.Tweet,
	replyRepo TweetsStorer,
	userRepo TweetUserFetcher,
	notifyRepo TweetNotifier,
	streamer TweetStreamer,
) (any, error) {
	rootId := strings.TrimPrefix(ev.RootId, domain.RetweetPrefix)
	parentId := strings.TrimPrefix(*ev.ParentId, domain.RetweetPrefix)
	id := strings.TrimPrefix(ev.Id, domain.RetweetPrefix)

	hasMedia := len(ev.ImageKeys) > 0 || (ev.VideoKey != nil && *ev.VideoKey != "") || len(ev.Voices) > 0
	if hasMedia && ev.ParentUserId != nil {
		parent, err := replyRepo.Get(*ev.ParentUserId, parentId)
		if err == nil && parent.IsSponsored() {
			return nil, warpnet.WarpError("reply: a sponsored tweet takes text-only replies")
		}
	}

	ownNodeInfo := streamer.NodeInfo()
	// The network-wide (CRDT) reply counter is bumped only on the replier's
	// own node, so a reply stored on both the replier's and the parent
	// author's node is counted once.
	reply, err := replyRepo.AddReply(domain.Tweet{
		CreatedAt:    ev.CreatedAt,
		Id:           id,
		ParentId:     &parentId,
		ParentUserId: ev.ParentUserId,
		RootId:       rootId,
		Text:         ev.Text,
		UserId:       ev.UserId,
		Username:     ev.Username,
		ImageKeys:    ev.ImageKeys,
		VideoKey:     ev.VideoKey,
		Voices:       ev.Voices,
		Poll:         ev.Poll,
	}, ev.UserId == ownNodeInfo.OwnerId)
	if err != nil {
		log.Errorf("reply handler failed: %v", err)
		return nil, err
	}

	var parentUserId string
	if ev.ParentUserId != nil {
		parentUserId = *ev.ParentUserId
	}
	if ev.UserId == ownNodeInfo.OwnerId {
		go notifyMentioned(userRepo, streamer, reply, parentUserId)
	}
	if parentUserId == "" {
		return reply, nil
	}

	parentUser, err := userRepo.Get(parentUserId)
	if errors.Is(err, database.ErrUserNotFound) {
		return reply, nil
	}
	if err != nil {
		return nil, err
	}

	isOwnTweetReply := parentUserId == ownNodeInfo.OwnerId
	if isOwnTweetReply {
		if ev.UserId != ownNodeInfo.OwnerId {
			if err := notifyRepo.Add(domain.Notification{
				Type:        domain.NotificationReplyType,
				Text:        ev.Username + " replied to your tweet",
				RecepientId: parentUserId,
				ActorId:     ev.UserId,
				TweetId:     parentId,
			}); err != nil {
				log.Errorf("reply handler: adding notification: %v", err)
			}
		}
		return reply, nil
	}
	if parentUser.NodeId == "" || ownNodeInfo.ID.String() == parentUser.NodeId {
		return reply, nil
	}

	// Forward the normalized/stored reply (prefix-stripped ids) so peers
	// build identical thread keys.
	go forwardToUser(parentUserId, event.PUBLIC_POST_REPLY, domain.Tweet{
		CreatedAt:    reply.CreatedAt,
		Id:           reply.Id,
		ParentId:     reply.ParentId,
		ParentUserId: reply.ParentUserId,
		RootId:       reply.RootId,
		Text:         reply.Text,
		UserId:       reply.UserId,
		Username:     reply.Username,
		ImageKeys:    reply.ImageKeys,
		VideoKey:     reply.VideoKey,
		Voices:       reply.Voices,
		Poll:         reply.Poll,
	}, userRepo, streamer)

	return reply, nil
}

func StreamGetTweetHandler(
	repo TweetsStorer,
	authRepo OwnerTweetStorer,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("empty tweet id")
		}
		owner := authRepo.GetOwner()
		if repo.IsBlocklisted(ev.TweetId) {
			// Only the owner may open a hidden tweet, from the copy kept here.
			tweet, err := localTweet(repo, *ev)
			isPeer := warpnet.VerifyAuthorship(s, owner.NodeId) != nil
			if isPeer || err != nil || tweet.Moderation == nil || !tweet.Moderation.IsRevealable() {
				return nil, warpnet.WarpError("tweet is moderated")
			}
			return tweet, nil
		}

		isMyOwnTweet := ev.UserId == owner.UserId
		if isMyOwnTweet {
			tweet, err := localTweet(repo, *ev)
			if err != nil {
				return nil, err
			}
			if warpnet.VerifyAuthorship(s, owner.NodeId) == nil {
				return tweet, nil
			}
			teaser := tweet.Teaser()
			return signOwnTweet(authRepo, teaser), nil
		}

		authorId := ev.UserId
		tweet, err := localTweet(repo, *ev)
		if errors.Is(err, database.ErrTweetNotFound) {
			// Only the owner's retweet may be stored here. A wrong author id
			// can also lead to the owner's sponsored tweet, hence the teaser.
			ev.UserId = owner.UserId
			tweet, err = localTweet(repo, *ev)
			tweet = tweet.Teaser()
		}
		if errors.Is(err, database.ErrTweetNotFound) {
			ev.UserId = authorId
			tweet, fetchErr := fetchTweet(userRepo, streamer, *ev)
			if errors.Is(fetchErr, warpnet.ErrNodeIsOffline) {
				return nil, err
			}
			return tweet, fetchErr
		}
		if err != nil {
			return nil, err
		}

		if tweet.UserId != owner.UserId {
			go refreshTweetBackground(repo, userRepo, streamer, *ev, tweet.UserId)
		}
		return tweet, nil
	}
}

// StreamGetUserRepliesHandler serves the replies a user left under any tweet.
// Only the author's node has them all; the local index answers when that
// node can't.
func StreamGetUserRepliesHandler(
	repo UserRepliesStorer,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetAllTweetsEvent]()
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		ownNodeInfo := streamer.NodeInfo()
		var author domain.User
		if ev.UserId != ownNodeInfo.OwnerId {
			author, _ = userRepo.Get(ev.UserId)
		}
		if author.NodeId != "" && author.NodeId != ownNodeInfo.ID.String() {
			data, err := streamer.GenericStream(author.NodeId, event.PUBLIC_GET_REPLIES, ev)
			var (
				possibleError event.ResponseError
				resp          event.TweetsResponse
			)
			_ = json.Unmarshal(data, &possibleError)
			switch {
			case errors.Is(err, warpnet.ErrNodeIsOffline):
			case err != nil || possibleError.Message != "":
				log.Errorf("get user replies: forward to %s: %v %s", author.NodeId, err, possibleError.Message)
			case json.Unmarshal(data, &resp) == nil:
				return resp, nil
			}
		}

		replies, cursor, err := repo.GetUserReplies(ev.UserId, ev.Limit, ev.Cursor)
		if err != nil {
			return nil, err
		}
		return event.TweetsResponse{
			Cursor: cursor,
			Tweets: replies,
			UserId: ev.UserId,
		}, nil
	}
}

// replyParent returns the partition a reply is stored under: its ParentId,
// falling back to RootId (they coincide for a direct reply to the thread
// root). Empty means the target is not addressed as a reply.
func replyParent(parentId, rootId string) string {
	if parentId != "" {
		return parentId
	}
	return rootId
}

// localTweet resolves a tweet from local storage: a reply (addressed by a
// parent distinct from itself) is read from the thread index under its
// parent, anything else from the timeline keyspace.
func localTweet(repo TweetsStorer, ev event.GetTweetEvent) (domain.Tweet, error) {
	if parent := replyParent(ev.ParentId, ev.RootId); parent != "" && parent != ev.TweetId {
		parentId := strings.TrimPrefix(parent, domain.RetweetPrefix)
		id := strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)
		if t, err := repo.GetReply(parentId, id); err == nil {
			return t, nil
		}
	}
	return repo.Get(ev.UserId, ev.TweetId)
}

// fetchTweet asks the author's node for the tweet.
func fetchTweet(userRepo TweetUserFetcher, streamer TweetStreamer, ev event.GetTweetEvent) (domain.Tweet, error) {
	var tweet domain.Tweet
	author, err := userRepo.Get(ev.UserId)
	if err != nil {
		return tweet, err
	}
	resp, err := streamer.GenericStream(author.NodeId, event.PUBLIC_GET_TWEET, ev)
	if err != nil {
		return tweet, err
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(resp, &possibleError); possibleError.Message != "" {
		return tweet, possibleError
	}
	err = json.Unmarshal(resp, &tweet)
	return tweet, err
}

// refreshTweetBackground takes over the author's later edit of a tweet stored here.
// Only the stored author is asked: the one a request names may be wrong.
func refreshTweetBackground(
	repo TweetsStorer, userRepo TweetUserFetcher, streamer TweetStreamer, ev event.GetTweetEvent, authorId string,
) {
	request := ev
	request.UserId = authorId
	fresh, err := fetchTweet(userRepo, streamer, request)
	if err != nil {
		log.Debugf("get tweet: refresh %s: %v", ev.TweetId, err)
		return
	}
	stored, err := localTweet(repo, ev)
	if err != nil || fresh.UpdatedAt == nil {
		return
	}
	if stored.UpdatedAt != nil && !fresh.UpdatedAt.After(*stored.UpdatedAt) {
		return
	}

	stored.Text = fresh.Text
	stored.UpdatedAt = fresh.UpdatedAt
	stored.SignedRecord = fresh.SignedRecord
	if stored.IsReply() {
		_, err = repo.AddReply(stored, false)
	} else {
		_, err = repo.Create(ev.UserId, stored)
	}
	if err != nil {
		log.Errorf("get tweet: storing refreshed %s: %v", ev.TweetId, err)
	}
}

func StreamGetTweetsHandler(
	repo TweetsStorer,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
	copyRepo TweetImageHashStorer,
	authRepo OwnerTweetStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetAllTweetsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}

		// Thread context (RootId or ParentId) means "get the replies under a
		// tweet": replies are tweets with a parent, served from the thread
		// index. A plain timeline/profile request carries only UserId.
		if ev.RootId != "" || ev.ParentId != "" {
			return getThreadReplies(repo, userRepo, streamer, *ev)
		}

		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		tweets, cursor, err := repo.List(
			ev.UserId, ev.Limit, ev.Cursor,
		)
		if err != nil {
			return nil, err
		}

		if len(tweets) != 0 {
			go refreshTweetsBackground(repo, userRepo, *ev, streamer, copyRepo)
		} else {
			refreshTweetsBackground(repo, userRepo, *ev, streamer, copyRepo)

			tweets, cursor, _ = repo.List(
				ev.UserId, ev.Limit, ev.Cursor,
			)
		}

		// A copy this node knows moderated, a retweet of one included, goes
		// to no other node; the owner gets only one marked revealable.
		// Another node gets no paid content either.
		isPeer := warpnet.VerifyAuthorship(s, streamer.NodeInfo().ID.String()) != nil
		served := tweets[:0]
		for _, tweet := range tweets {
			isHidden := repo.IsBlocklisted(strings.TrimPrefix(tweet.Id, domain.RetweetPrefix)) ||
				(tweet.Moderation != nil && !bool(tweet.Moderation.IsOk))
			isRevealable := tweet.Moderation != nil && tweet.Moderation.IsRevealable()
			if isHidden && (isPeer || !isRevealable) {
				continue
			}
			if isPeer {
				teaser := tweet.Teaser()
				tweet = signOwnTweet(authRepo, teaser)
			}
			served = append(served, tweet)
		}
		tweets = served

		return event.TweetsResponse{
			Cursor: cursor,
			Tweets: tweets,
			UserId: ev.UserId,
		}, nil
	}
}

func refreshTweetsBackground(
	repo TweetsStorer,
	userRepo TweetUserFetcher,
	ev event.GetAllTweetsEvent,
	streamer TweetStreamer,
	copyRepo TweetImageHashStorer,
) {
	ownNodeInfo := streamer.NodeInfo()
	if ownNodeInfo.OwnerId == ev.UserId {
		return
	}
	otherUser, err := userRepo.Get(ev.UserId)
	if errors.Is(err, database.ErrUserNotFound) {
		return
	}
	if err != nil {
		log.Errorf("get tweets handler: get user: %v", err)
		return
	}
	if ownNodeInfo.ID.String() == otherUser.NodeId {
		return
	}

	tweetsDataResp, err := streamer.GenericStream(
		otherUser.NodeId,
		event.PUBLIC_GET_TWEETS,
		ev,
	)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		log.Debugf("get tweets handler: stream: %v", err)
		return
	}
	if err != nil {
		log.Errorf("get tweets handler: stream: %v", err)
		return
	}

	var possibleError event.ResponseError
	if _ = json.Unmarshal(tweetsDataResp, &possibleError); possibleError.Message != "" {
		log.Errorf("get tweets handler: unmarshal other tweets error response: %s", possibleError.Message)
		return
	}

	var tweetsResp event.TweetsResponse
	if err := json.Unmarshal(tweetsDataResp, &tweetsResp); err != nil {
		log.Errorf("get tweets handler: unmarshalresponse: %s", tweetsDataResp)
		return
	}

	for _, tweet := range tweetsResp.Tweets {
		if repo.IsBlocklisted(strings.TrimPrefix(tweet.Id, domain.RetweetPrefix)) {
			continue
		}
		// Cache under the list's owner: a retweet in it carries the source
		// author's UserId and does not belong to that author's own tweets.
		_, _ = repo.CreateWithTTL(ev.UserId, tweet, time.Hour*24*30) //nolint:mnd
		if tweet.UserId != ev.UserId || !tweet.IsSponsored() || len(tweet.ImageHashes) == 0 {
			continue
		}
		hashes := domain.TweetImageHashes{UserId: tweet.UserId, TweetId: tweet.Id, Hashes: tweet.ImageHashes}
		if err := copyRepo.SetImageHashes(hashes); err != nil {
			log.Errorf("get tweets handler: storing image hashes of %s: %v", tweet.Id, err)
		}
	}
}

// getThreadReplies serves the direct replies to a tweet — a flat list of
// tweets whose ParentId is that tweet. It is one level of the tree; clients
// walk deeper by re-querying with each reply as the parent.
func getThreadReplies(
	repo TweetsStorer,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
	ev event.GetAllTweetsEvent,
) (any, error) {
	// The replies are partitioned by their parent tweet. Clients may name it
	// as ParentId, or as RootId when the parent is the thread root itself.
	parentId := strings.TrimPrefix(replyParent(ev.ParentId, ev.RootId), domain.RetweetPrefix)

	replies, cursor, err := repo.GetReplies(parentId, ev.Limit, ev.Cursor)
	if err != nil {
		return nil, err
	}

	// The parent author's node holds the whole thread (every reply is
	// forwarded there on creation): wait for it only while the cache is
	// behind the network count.
	cachedNum, _ := repo.TweetsCount(parentId)
	networkNum, _ := repo.RepliesCount(parentId)
	if len(replies) != 0 && cachedNum >= networkNum {
		go refreshRepliesBackground(repo, userRepo, streamer, ev, parentId, replies)
	} else {
		refreshRepliesBackground(repo, userRepo, streamer, ev, parentId, replies)
		replies, cursor, _ = repo.GetReplies(parentId, ev.Limit, ev.Cursor)
	}
	return event.TweetsResponse{
		Cursor: cursor,
		Tweets: replies,
		UserId: parentId,
	}, nil
}

func refreshRepliesBackground(
	repo TweetsStorer,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
	ev event.GetAllTweetsEvent,
	parentId string,
	cached []domain.Tweet,
) {
	if ev.RootUserId == "" {
		return
	}
	ownNodeInfo := streamer.NodeInfo()
	author, err := userRepo.Get(ev.RootUserId)
	if err != nil || author.NodeId == "" || author.NodeId == ownNodeInfo.ID.String() {
		return
	}
	data, err := streamer.GenericStream(author.NodeId, event.PUBLIC_GET_TWEETS, ev)
	if err != nil {
		log.Errorf("get replies: forward to %s: %v", author.NodeId, err)
		return
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(data, &possibleError); possibleError.Message != "" {
		log.Errorf("get replies: forward to %s: %s", author.NodeId, possibleError.Message)
		return
	}
	var resp event.TweetsResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return
	}

	served := make(map[string]bool, len(resp.Tweets))
	for _, reply := range resp.Tweets {
		served[reply.Id] = true
		if !repo.IsBlocklisted(reply.Id) {
			_, _ = repo.AddReply(reply, false)
		}
	}
	// Only the whole thread tells a deleted or moderated reply; own replies
	// stay, the home node may have missed them.
	if (ev.Cursor != nil && *ev.Cursor != "") || resp.Cursor != "end" {
		return
	}
	for _, reply := range cached {
		if !served[reply.Id] && reply.UserId != ownNodeInfo.OwnerId {
			_, _ = repo.DeleteReply(parentId, reply.Id, false)
		}
	}
}

type ReactionTweetStorer interface {
	React(tweetId, userId, emoji string, isTransitive bool) (reactionsNum uint64, err error)
	Unreact(tweetId, userId string, isTransitive bool) (reactionsNum uint64, err error)
	ReactionsCount(tweetId string) (reactionsNum uint64, err error)
	Reactors(tweetId string, limit *uint64, cursor *string) (reactors []string, cur string, err error)
	Reactions(tweetId string) (map[string]uint64, error)
	Reaction(tweetId, userId string) (string, error)
}

func StreamDeleteTweetHandler(
	broadcaster TweetBroadcaster,
	authRepo OwnerTweetStorer,
	repo TweetsStorer,
	timelineRepo TimelineUpdater,
	reactionRepo ReactionTweetStorer,
	mediaRepo TweetMediaDeleter,
	streamer TweetStreamer,
	userRepo TweetUserFetcher,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.DeleteTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("empty tweet id")
		}

		// A reply is addressed by its parent (ParentId, or RootId as fallback):
		// delete it from the thread index under its parent and forward the
		// deletion to the parent author's node.
		if parent := replyParent(ev.ParentId, ev.RootId); parent != "" && parent != ev.TweetId {
			return deleteReply(*ev, repo, streamer, userRepo)
		}

		// Deleting an own tweet only cleans up local state here; the shared
		// (CRDT) like/retweet counts are owned by the actors' own nodes, so
		// this node must not adjust them (isTransitive=false).
		_, err = reactionRepo.Unreact(strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix), ev.UserId, false)
		if err != nil && !errors.Is(err, database.ErrReactionsNotFound) {
			log.Errorf("delete tweet: unliking tweet: %v", err)
		}

		sourceId := strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)
		deleted, _ := repo.Get(ev.UserId, sourceId)

		// Nothing stored under this id: a repeated delete still removes a feed
		// entry the first one left behind, and the caller learns nothing was
		// deleted, which matters for a reply addressed without its parent.
		err = repo.Delete(ev.UserId, sourceId)
		if errors.Is(err, database.ErrTweetNotFound) {
			if err := timelineRepo.DeleteTweetFromTimeline(ev.UserId, ev.TweetId); err != nil {
				log.Errorf("delete tweet: timeline delete: %v", err)
			}
			return nil, err
		}
		if err != nil {
			return nil, err
		}

		// Unwound after the delete: a retweet stored later than this read sees
		// the source gone and unwinds itself.
		t, _ := repo.Get(ev.UserId, domain.RetweetPrefix+sourceId)
		if t.RetweetedBy != nil {
			_ = repo.UnRetweet(*t.RetweetedBy, t.Id, false)
		}
		for _, id := range []string{sourceId, domain.RetweetPrefix + sourceId} {
			if err := timelineRepo.DeleteTweetFromTimeline(ev.UserId, id); err != nil {
				log.Errorf("delete tweet: timeline delete: %v", err)
			}
		}

		owner := authRepo.GetOwner()
		isMyOwnTweet := owner.UserId == ev.UserId
		isOwnMedia := isMyOwnTweet && deleted.UserId == owner.UserId && deleted.RetweetedBy == nil &&
			!deleted.IsSponsored() && !strings.HasPrefix(ev.TweetId, domain.RetweetPrefix)
		if isOwnMedia {
			if err := deleteTweetMedia(mediaRepo, deleted); err != nil {
				log.Errorf("delete tweet: media delete: %v", err)
			}
		}
		if isMyOwnTweet {
			respTweetEvent := event.DeleteTweetEvent{
				UserId:  ev.UserId,
				TweetId: ev.TweetId,
			}
			bt, _ := json.Marshal(respTweetEvent)
			if err := broadcaster.PublishUpdateToFollowers(owner.UserId, event.PUBLIC_DELETE_TIMELINE, bt); err != nil {
				log.Infoln("broadcaster publish owner tweet update:", err)
			}
		}

		return event.Accepted, nil
	}
}

func deleteReply(
	ev event.DeleteTweetEvent,
	repo TweetsStorer,
	streamer TweetStreamer,
	userRepo TweetUserFetcher,
) (any, error) {
	parentId := strings.TrimPrefix(replyParent(ev.ParentId, ev.RootId), domain.RetweetPrefix)
	id := strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)

	reply, err := repo.GetReply(parentId, id)
	if err != nil {
		return nil, err
	}
	ownerId := streamer.NodeInfo().OwnerId
	isOwnReply := reply.UserId == ownerId
	if !isOwnReply {
		root, err := repo.Get(ownerId, reply.RootId)
		if err != nil || root.UserId != ownerId {
			return nil, ErrForeignReply
		}
	}

	// Mirror handleNewReply: only the replier's own node adjusts the
	// network-wide (CRDT) counter.
	if _, err := repo.DeleteReply(parentId, id, isOwnReply); err != nil {
		log.Errorf("delete reply handler failed: %v", err)
		return nil, err
	}
	if isOwnReply && reply.ParentUserId != nil {
		go forwardToUser(*reply.ParentUserId, event.PUBLIC_DELETE_REPLY, event.DeleteTweetEvent{
			TweetId:  id,
			UserId:   reply.UserId,
			ParentId: parentId,
			RootId:   reply.RootId,
		}, userRepo, streamer)
	}

	return event.Accepted, nil
}

// forwardToUser hands a change of an own reply to the parent tweet
// author's node, which serves the thread. It runs after the local change,
// which stands whatever that node answers; the outbox redelivers to an
// offline node, so the owner never waits for the dial.
func forwardToUser(
	userId string, route stream.WarpRoute, body any, userRepo TweetUserFetcher, streamer TweetStreamer,
) {
	if userRepo == nil || streamer == nil || userId == "" || userId == streamer.NodeInfo().OwnerId {
		return
	}
	user, err := userRepo.Get(userId)
	if err != nil || user.NodeId == "" || user.NodeId == streamer.NodeInfo().ID.String() {
		return
	}
	resp, err := streamer.GenericStream(user.NodeId, route, body)
	if errors.Is(err, warpnet.ErrNodeIsOffline) {
		return
	}
	if err != nil {
		log.Errorf("tweet: forward %s to %s: %v", route, user.NodeId, err)
		return
	}
	var possibleError event.ResponseError
	if _ = json.Unmarshal(resp, &possibleError); possibleError.Code != 0 {
		log.Errorf("tweet: forward %s: %s", route, possibleError.Message)
	}
}

// notifyMentioned tells the nodes of the users the owner's tweet mentions.
// notifiedId is a user the tweet notifies anyway: the author it replies to.
// The outbox redelivers to an offline node.
func notifyMentioned(userRepo TweetUserFetcher, streamer TweetStreamer, tweet domain.Tweet, notifiedId string) {
	ownNodeInfo := streamer.NodeInfo()
	ev := event.MentionEvent{UserId: tweet.UserId, TweetId: tweet.Id}
	if tweet.ParentId != nil {
		ev.ParentId = *tweet.ParentId
	}

	for _, user := range listMentioned(userRepo, tweet.Text) {
		if user.Id == ownNodeInfo.OwnerId || user.Id == notifiedId {
			continue
		}
		if user.NodeId == "" || user.NodeId == ownNodeInfo.ID.String() {
			continue
		}
		if bridge.IsBridged(user.Network) || user.NodeId == bridge.GatewayNodeID() {
			continue
		}
		forwardToUser(user.Id, event.PUBLIC_POST_MENTION, ev, userRepo, streamer)
	}
}

// listMentioned resolves what follows an @: a user id, which the mobile
// clients insert, or a username. Usernames are not unique, so one may stand
// for several users.
func listMentioned(userRepo TweetUserFetcher, text string) []domain.User {
	var (
		users []domain.User
		seen  = make(map[string]struct{})
	)
	for _, match := range tweetMentionRe.FindAllStringSubmatch(text, -1) {
		name, isBridgedHandle := match[1], match[2] != ""
		if _, ok := seen[strings.ToLower(name)]; ok || isBridgedHandle {
			continue
		}
		seen[strings.ToLower(name)] = struct{}{}

		found, err := findMentioned(userRepo, name)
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

func findMentioned(userRepo TweetUserFetcher, name string) ([]domain.User, error) {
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

// StreamEditReplyHandler applies a reply author's edit to the copy of the
// reply this node keeps as the parent tweet's author.
func StreamEditReplyHandler(repo TweetsStorer, userRepo TweetUserFetcher, streamer TweetStreamer) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.EditTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("edit reply: empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("edit reply: empty tweet id")
		}
		parentId := strings.TrimPrefix(replyParent(ev.ParentId, ev.RootId), domain.RetweetPrefix)
		if parentId == "" || parentId == ev.TweetId {
			return nil, warpnet.WarpError("edit reply: empty parent id")
		}
		if ev.Text == "" {
			return nil, warpnet.WarpError("edit reply: empty text")
		}
		if len(ev.Text) > tweetByteLimit {
			return nil, warpnet.WarpError("tweet text is too long")
		}
		if _, err := authorship.VerifyActor(userRepo, streamer, s, ev.UserId); err != nil {
			return nil, err
		}

		reply, err := repo.GetReply(parentId, ev.TweetId)
		if err != nil {
			return nil, err
		}
		if reply.UserId != ev.UserId {
			return nil, warpnet.ErrForeignAuthor
		}
		reply.Text = ev.Text
		if err := repo.UpdateReply(parentId, reply); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

// StreamDeleteReplyHandler removes a reply its author deleted from the copy
// this node keeps as the parent tweet's author.
func StreamDeleteReplyHandler(repo TweetsStorer, userRepo TweetUserFetcher, streamer TweetStreamer) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.DeleteTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("delete reply: empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("delete reply: empty tweet id")
		}
		parentId := strings.TrimPrefix(replyParent(ev.ParentId, ev.RootId), domain.RetweetPrefix)
		if parentId == "" || parentId == ev.TweetId {
			return nil, warpnet.WarpError("delete reply: empty parent id")
		}
		if _, err := authorship.VerifyActor(userRepo, streamer, s, ev.UserId); err != nil {
			return nil, err
		}

		id := strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)
		reply, err := repo.GetReply(parentId, id)
		if errors.Is(err, database.ErrTweetNotFound) {
			return event.Accepted, nil
		}
		if err != nil {
			return nil, err
		}
		if reply.UserId != ev.UserId {
			return nil, warpnet.ErrForeignAuthor
		}
		// The replier's own node adjusts the network-wide (CRDT) counter.
		if _, err := repo.DeleteReply(parentId, id, false); err != nil {
			return nil, err
		}
		return event.Accepted, nil
	}
}

type RetweetsTweetStorer interface {
	Get(userID, tweetID string) (tweet domain.Tweet, err error)
	NewRetweet(tweet domain.Tweet, isTransitive bool) (_ domain.Tweet, err error)
	UnRetweet(retweetedByUserID, tweetId string, isTransitive bool) error
	RetweetsCount(tweetId string) (uint64, error)
	Retweeters(tweetId string, limit *uint64, cursor *string) (_ []string, cur string, err error)
}

type RepliesTweetCounter interface {
	RepliesCount(tweetId string) (reactionsNum uint64, err error)
}

// CRDTReactionsCounter provides CRDT-based likes counting
type CRDTReactionsCounter interface {
	GetReactionsCount(tweetID string) (uint64, error)
}

// CRDTRetweetsCounter provides CRDT-based retweets counting
type CRDTRetweetsCounter interface {
	GetRetweetsCount(tweetID string) (uint64, error)
}

// CRDTRepliesCounter provides CRDT-based replies counting
type CRDTRepliesCounter interface {
	GetRepliesCount(tweetID string) (uint64, error)
}

func StreamGetTweetStatsHandler(
	tweetRepo TweetsStorer,
	authRepo OwnerTweetStorer,
	reactionRepo ReactionTweetStorer,
	retweetRepo RetweetsTweetStorer,
	replyRepo RepliesTweetCounter,
	userRepo TweetUserFetcher,
	streamer TweetStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.GetTweetStatsEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		err := json.Unmarshal(buf, ev)
		if err != nil {
			return nil, err
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("empty tweet id")
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("empty user id")
		}

		owner := authRepo.GetOwner()

		isMyOwnTweet := ev.UserId == owner.UserId
		if !isMyOwnTweet { //nolint:nestif
			u, err := userRepo.Get(ev.UserId)
			if err != nil && !errors.Is(err, database.ErrUserNotFound) {
				return nil, err
			}

			if err == nil && owner.NodeId != u.NodeId {
				statsResp, err := streamer.GenericStream(
					u.NodeId,
					event.PUBLIC_GET_TWEET_STATS,
					ev,
				)
				if err != nil && !errors.Is(err, warpnet.ErrNodeIsOffline) {
					log.Errorf("stream other stats handler failed: %v", err)
					return nil, err
				}
				var possibleError event.ResponseError
				if err == nil {
					_ = json.Unmarshal(statsResp, &possibleError)
				}
				if possibleError.Message != "" {
					log.Warnf("get tweet stats: node %s answered: %s", u.NodeId, possibleError.Message)
				}
				if err == nil && possibleError.Message == "" {
					var stats event.TweetStatsResponse
					if err := json.Unmarshal(statsResp, &stats); err != nil {
						return nil, fmt.Errorf("fetching tweet stats response: %w", err)
					}

					// The author's node answered with its own owner's
					// reaction; ours is only knowable here.
					stats.MyReaction = ownReaction(
						reactionRepo,
						strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix),
						owner.UserId,
					)
					return stats, nil
				}
			}
			// Author unknown locally, their node maybe offline or unable to
			// answer (the gateway relays a 404 for a deleted Fediverse post):
			// fall through to the local CRDT-replicated counts instead of
			// fabricating an all-zero response (mirrors the view handler's fallback).
		}

		var (
			retweetsCount  uint64
			reactionsCount uint64
			repliesCount   uint64
			viewsCount     uint64
			reactions      map[string]uint64
			ctx, cancelF   = context.WithDeadline(context.Background(), time.Now().Add(time.Second*5)) //nolint:mnd
			g, _           = errgroup.WithContext(ctx)
			tweetId        = strings.TrimPrefix(ev.TweetId, domain.RetweetPrefix)
		)
		defer cancelF()

		g.Go(func() (retweetsErr error) {
			retweetsCount, retweetsErr = retweetRepo.RetweetsCount(tweetId)
			if errors.Is(retweetsErr, database.ErrTweetNotFound) {
				return nil
			}
			return retweetsErr
		})
		g.Go(func() (reactionsErr error) {
			reactionsCount, reactionsErr = reactionRepo.ReactionsCount(tweetId)
			if errors.Is(reactionsErr, database.ErrReactionsNotFound) {
				return nil
			}
			return reactionsErr
		})
		g.Go(func() (reactionsErr error) {
			reactions, reactionsErr = reactionRepo.Reactions(tweetId)
			if errors.Is(reactionsErr, database.ErrReactionsNotFound) {
				return nil
			}
			return reactionsErr
		})
		g.Go(func() (repliesErr error) {
			repliesCount, repliesErr = replyRepo.RepliesCount(tweetId)
			if errors.Is(repliesErr, database.ErrReplyNotFound) {
				return nil
			}
			return repliesErr
		})
		g.Go(func() (viewsErr error) {
			viewsCount, viewsErr = tweetRepo.GetViewsCount(tweetId)
			if errors.Is(viewsErr, database.ErrViewsNotFound) {
				return nil
			}
			return viewsErr
		})
		if err = g.Wait(); err != nil {
			log.Errorf("get tweet stats: %s %v", buf, err)
		}
		return event.TweetStatsResponse{
			TweetId:        ev.TweetId,
			ViewsCount:     viewsCount,
			RetweetsCount:  retweetsCount,
			ReactionsCount: reactionsCount,
			RepliesCount:   repliesCount,
			Reactions:      reactions,
			MyReaction:     ownReaction(reactionRepo, tweetId, owner.UserId),
		}, nil
	}
}

func StreamPinTweetHandler(repo TweetsStorer, userRepo TweetUserFetcher) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.PinTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		return setPinnedFromEvent(buf, pool, repo, userRepo, s, true)
	}
}

func StreamUnpinTweetHandler(repo TweetsStorer, userRepo TweetUserFetcher) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.PinTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		return setPinnedFromEvent(buf, pool, repo, userRepo, s, false)
	}
}

func StreamEditTweetHandler(
	repo TweetsStorer, timelineRepo TimelineUpdater, userRepo TweetUserFetcher, streamer TweetStreamer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.EditTweetEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}
		if ev.UserId == "" {
			return nil, warpnet.WarpError("edit tweet: empty user id")
		}
		if ev.TweetId == "" {
			return nil, warpnet.WarpError("edit tweet: empty tweet id")
		}
		if ev.Text == "" {
			return nil, warpnet.WarpError("edit tweet: empty text")
		}
		if len(ev.Text) > tweetByteLimit {
			return nil, warpnet.WarpError("tweet text is too long")
		}

		// A reply lives in the thread index under its parent, not among the
		// author's tweets.
		parent := strings.TrimPrefix(replyParent(ev.ParentId, ev.RootId), domain.RetweetPrefix)
		isReply := parent != "" && parent != ev.TweetId
		namespace := ev.UserId
		if isReply {
			namespace = parent
		}

		existing, err := repo.Get(namespace, ev.TweetId)
		if err != nil {
			return nil, err
		}
		if existing.UserId != ev.UserId {
			return nil, warpnet.ErrForeignAuthor
		}
		if existing.IsSponsored() {
			return nil, warpnet.WarpError("edit tweet: a sponsored tweet cannot be edited")
		}
		if existing.Text == ev.Text {
			// No-op edit — return the existing tweet without recording a revision.
			return event.EditTweetResponse(existing), nil
		}

		// Append the *previous* text as a revision so the user can see what
		// the tweet looked like before this edit.
		if _, err := repo.AppendEdit(domain.TweetEdit{
			OriginalTweetId: existing.Id,
			UserId:          existing.UserId,
			Text:            existing.Text,
		}); err != nil {
			return nil, err
		}

		updated := existing
		updated.Text = ev.Text
		if isReply {
			err = repo.UpdateReply(parent, updated)
		} else {
			err = repo.Update(updated)
		}
		if err != nil {
			return nil, err
		}
		if isReply && existing.ParentUserId != nil {
			go forwardToUser(*existing.ParentUserId, event.PUBLIC_POST_REPLY_EDIT, event.EditTweetEvent{
				TweetId:  existing.Id,
				UserId:   existing.UserId,
				ParentId: parent,
				RootId:   existing.RootId,
				Text:     ev.Text,
			}, userRepo, streamer)
		}
		// Re-fetch so the response carries the storage-canonical UpdatedAt.
		out, err := repo.Get(namespace, existing.Id)
		if err != nil {
			return nil, err
		}

		// Refresh the author's own timeline copy. The timeline stores
		// a snapshot of the tweet at the time it was added, so without
		// this refresh the Home feed would keep serving the pre-edit
		// text until the timeline entry is naturally rewritten.
		if timelineRepo != nil && !isReply {
			if err := timelineRepo.AddTweetToTimeline(out.UserId, out); err != nil {
				log.Warnf("edit tweet: timeline refresh failed: %v", err)
			}
			// A delete that landed before the refresh has already cleaned the
			// timeline, so the refresh just brought the tweet back.
			if _, err := repo.Get(out.UserId, out.Id); errors.Is(err, database.ErrTweetNotFound) {
				if err := timelineRepo.DeleteTweetFromTimeline(out.UserId, out.Id); err != nil {
					log.Errorf("edit tweet: timeline delete: %v", err)
				}
				return nil, err
			}
		}

		// Cancel every plain retweet of this tweet — they were
		// retweeting the *original* content, and on an edit that
		// consent shouldn't carry over. Quote-style retweets live as
		// their own tweets and aren't enumerated here; the reader
		// detects an edited source via the comparison of source
		// UpdatedAt and the quote's CreatedAt and surfaces the source
		// as "unavailable".
		cancelRetweetsForEditedTweet(repo, timelineRepo, existing.UserId, existing.Id)

		return event.EditTweetResponse(out), nil
	}
}

// cancelRetweetsForEditedTweet iterates the retweeters index for
// tweetId on the local node and unretweets each one. Failures are
// logged and swallowed — a stuck retweet is not worth failing the
// edit response over. Cross-node propagation of the cancellation is
// out of scope.
func cancelRetweetsForEditedTweet(repo TweetsStorer, timelineRepo TimelineUpdater, authorId, tweetId string) {
	var cursor string
	limit := uint64(100)
	for {
		retweeters, cur, err := repo.Retweeters(tweetId, &limit, &cursor)
		if err != nil {
			log.Warnf("edit tweet: list retweeters of %s: %v", tweetId, err)
			return
		}
		for _, retweeterId := range retweeters {
			// Edits run on the author's node: only the author's own retweet is
			// counted (CRDT) and timelined here, like an unretweet; the other
			// retweeters' counts live on their nodes.
			isOwn := retweeterId == authorId
			if err := repo.UnRetweet(retweeterId, tweetId, isOwn); err != nil {
				log.Warnf("edit tweet: cancel retweet by %s of %s: %v", retweeterId, tweetId, err)
				continue
			}
			if isOwn && timelineRepo != nil {
				if err := timelineRepo.DeleteTweetFromTimeline(authorId, domain.RetweetPrefix+tweetId); err != nil {
					log.Warnf("edit tweet: timeline delete of retweet %s: %v", tweetId, err)
				}
			}
		}
		if cur == "" || uint64(len(retweeters)) < limit {
			return
		}
		cursor = cur
	}
}

// setPinnedFromEvent decodes the pin/unpin payload, enforces author-only
// pinning, and delegates the write.
func setPinnedFromEvent(
	buf []byte,
	pool *warpnet.ObjectPool[event.PinTweetEvent],
	repo TweetsStorer,
	userRepo TweetUserFetcher,
	s warpnet.WarpStream,
	pin bool,
) (any, error) {
	op := "unpin"
	if pin {
		op = "pin"
	}
	ev := pool.Get()
	defer pool.Release(ev)
	if err := json.Unmarshal(buf, ev); err != nil {
		return nil, err
	}
	if ev.UserId == "" {
		return nil, warpnet.WarpError(op + ": empty user id")
	}
	if ev.TweetId == "" {
		return nil, warpnet.WarpError(op + ": empty tweet id")
	}
	author, _ := userRepo.Get(ev.UserId)
	if err := warpnet.VerifyAuthorship(s, author.NodeId); err != nil {
		return nil, err
	}
	tw, err := repo.Get(ev.UserId, ev.TweetId)
	if err != nil {
		return nil, err
	}
	if tw.UserId != ev.UserId {
		return nil, warpnet.ErrForeignAuthor
	}
	if pin {
		return repo.Pin(ev.UserId, ev.TweetId)
	}
	return repo.Unpin(ev.UserId, ev.TweetId)
}

// ownReaction reports the emoji this node's owner put on the tweet. A
// reactor's row always lives on their own node, so the answer stays correct
// even when the counts themselves came from the author's node.
func ownReaction(repo ReactionTweetStorer, tweetId, ownerId string) string {
	if ownerId == "" {
		return ""
	}
	emoji, err := repo.Reaction(tweetId, ownerId)
	if err != nil {
		log.Warnf("tweet stats: own reaction: %v", err)
		return ""
	}
	return emoji
}

func deleteTweetMedia(mediaRepo TweetMediaDeleter, tweet domain.Tweet) error {
	var errs []error
	for _, key := range tweet.ImageKeys {
		errs = append(errs, mediaRepo.DeleteImage(tweet.UserId, key))
	}
	if tweet.VideoKey != nil {
		errs = append(errs, mediaRepo.DeleteVideo(tweet.UserId, *tweet.VideoKey))
	}
	return errors.Join(errs...)
}

func hashTweetImages(mediaRepo TweetImageFetcher, userId string, keys []string) ([]string, error) {
	hashes := make([]string, 0, len(keys))
	for _, key := range keys {
		img, err := mediaRepo.GetImage(userId, key)
		if err != nil {
			return nil, err
		}
		hash, _, err := media_meta.HashImage(string(img))
		if err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, nil
}

// signOwnTweet signs the owner's tweet that goes to another node.
func signOwnTweet(authRepo OwnerTweetStorer, tweet domain.Tweet) domain.Tweet {
	if tweet.UserId != authRepo.GetOwner().UserId {
		return tweet
	}
	signer := identity.NewSigner(authRepo.PrivateKey())
	record, err := signer.SignTweet(tweet)
	if err != nil {
		log.Errorf("sign tweet %s: %v", tweet.Id, err)
		return tweet
	}
	tweet.SignedRecord = record
	return tweet
}
