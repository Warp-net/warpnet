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
	"fmt"
	"sync"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

const (
	ErrNoObjectID            warpnet.WarpError = "no object id found"
	ErrNoUserID              warpnet.WarpError = "no user id found"
	ErrNoModeratorID         warpnet.WarpError = "moderation result without valid moderator id"
	ErrBadModeratorSignature warpnet.WarpError = "moderation result signature invalid"
	ErrNotWrittenByAuthor    warpnet.WarpError = "moderated text is not signed by its author's node"
)

const reporterVerdictWindow = 5 * time.Minute

type ModerationNotifier interface {
	Add(not domain.Notification) error
}

type ModerationTweetUpdater interface {
	Update(tweet domain.Tweet) error
	Delete(userID, tweetID string) error
	Blocklist(tweetId string) error
}

type ModerationUserUpdater interface {
	Get(userId string) (domain.User, error)
	Update(userId string, user domain.User) (domain.User, error)
}

type ModerationTimelineStorer interface {
	DeleteTweetFromTimeline(userID, tweetID string) error
	SetModeration(userId, tweetId string, moderation domain.TweetModeration) error
}

type ModerationAuthStorer interface {
	GetOwner() domain.Owner
}

// StreamModerationResultHandler receives a verdict from a moderator and
// applies it locally so this node's view of the offending object is
// downgraded. Two design notes:
//
//   - Isolation is shadow-style: the offender's own node never receives
//     this stream (the moderator only publishes the verdict to the
//     followers/observers pubsub topic, see IsolationProtocol). The
//     previous "notify the owner" branch was deleted because that defeats
//     the whole point — the offender would see a moderation notification.
//
//   - ModerationUserType marks the user-level moderation flag so clients
//     hide bio/displayName/url/website on the next render. The user row
//     stays on disk, only the Moderation sidecar is set.
func StreamModerationResultHandler(
	notifier ModerationNotifier,
	tweetRepo ModerationTweetUpdater,
	userRepo ModerationUserUpdater,
	timelineRepo ModerationTimelineStorer,
	authRepo ModerationAuthStorer,
	events warpnet.PeerEmitter,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.ModerationVerdictEvent]()
	var (
		notifiedMx sync.Mutex
		notified   = make(map[string]time.Time)
	)
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}

		// Verdicts travel via pubsub → SelfStream, so the stream
		// connection's RemotePeer is the local node, not the moderator.
		// Attribution and authenticity must come from the payload: the
		// signature has to verify against the pubkey embedded in the
		// ModeratorID peer id itself, otherwise anyone on the followers
		// topic could shadow-ban arbitrary users with a forged verdict.
		moderatorPeer := warpnet.FromStringToPeerID(ev.ModeratorID)
		if moderatorPeer == "" {
			log.Warnf("moderation: dropping verdict with malformed moderator id %q", ev.ModeratorID)
			return nil, ErrNoModeratorID
		}
		pubKey := warpnet.FromIDToPubKey(moderatorPeer)
		if len(pubKey) == 0 {
			log.Warnf("moderation: dropping verdict: cannot derive pubkey from moderator id %q", ev.ModeratorID)
			return nil, ErrNoModeratorID
		}
		if err := ev.Verify(pubKey); err != nil {
			log.Warnf("moderation: dropping verdict from %s: signature invalid: %v", ev.ModeratorID, err)
			return nil, ErrBadModeratorSignature
		}
		// A key of one's own is free, so the chair signature proves
		// nothing on its own: the verdict must recount from its votes.
		if err := ev.VerifyQuorum(); err != nil {
			log.Warnf("moderation: dropping verdict from %s: %v", ev.ModeratorID, err)
			return nil, err
		}
		moderatorId := ev.ModeratorID

		if ev.UserID == "" {
			reportMalformedVerdict(events, moderatorId)
			return nil, ErrNoUserID
		}
		if ev.Type == domain.ModerationTweetType && ev.ObjectID == nil {
			reportMalformedVerdict(events, moderatorId)
			return nil, ErrNoObjectID
		}

		// A quorum of free keys may still lie, and honest moderators may be
		// shown a fake, so a FAIL needs the text its author's node signed.
		var author domain.User
		if !bool(ev.Verdict) {
			var err error
			author, err = userRepo.Get(ev.UserID)
			if errors.Is(err, database.ErrUserNotFound) {
				// Without the author's NodeId there is nothing to check by.
				return event.Accepted, nil
			}
			if err != nil {
				log.Errorf("moderation: failed to fetch user: %v", err)
				return nil, err
			}
			verifier := identity.NewVerifier(author.ListNodeIds()...)
			var isWrittenByAuthor bool
			switch ev.Type {
			case domain.ModerationTweetType:
				tweet, err := verifier.VerifyTweet(ev.SignedRecord)
				isWrittenByAuthor = err == nil && tweet.Id == *ev.ObjectID && tweet.UserId == ev.UserID
			case domain.ModerationUserType:
				profile, err := verifier.VerifyProfile(ev.SignedRecord)
				isWrittenByAuthor = err == nil && profile.Id == ev.UserID
			default:
				log.Errorf("moderation handler: unknown event type %s", ev.Type.String())
				return event.Accepted, nil
			}
			if !isWrittenByAuthor {
				log.Warnf("moderation: dropping verdict from %s: the text is not signed by %s", ev.ModeratorID, ev.UserID)
				return nil, ErrNotWrittenByAuthor
			}
		}

		log.Infof("moderation: result type=%s user=%s result=%t reporter=%s",
			ev.Type.String(), ev.UserID, bool(ev.Verdict), ev.ReporterID)

		if ev.ReporterID != "" {
			objectID := ""
			if ev.ObjectID != nil {
				objectID = *ev.ObjectID
			}
			key := ev.ReporterID + "|" + ev.Type.String() + "|" + ev.UserID + "|" + objectID
			now := time.Now()
			notifiedMx.Lock()
			for k, at := range notified {
				if now.Sub(at) > reporterVerdictWindow {
					delete(notified, k)
				}
			}
			_, isDuplicate := notified[key]
			if !isDuplicate {
				notified[key] = now
			}
			notifiedMx.Unlock()
			if !isDuplicate {
				notifyReporter(notifier, authRepo, *ev)
			}
		}

		// An OK verdict only ever arrives on the reporter-bound delivery
		// (the followers broadcast carries FAIL verdicts exclusively) and
		// must not touch local state: without this guard the reporter's
		// own copy of the reported tweet would get a moderation sidecar
		// and fall out of their timeline even though the moderator
		// cleared it.
		if bool(ev.Verdict) {
			return event.Accepted, nil
		}

		switch ev.Type {
		case domain.ModerationTweetType:
			tweet := domain.Tweet{
				Id:     *ev.ObjectID,
				UserId: ev.UserID,
				Moderation: &domain.TweetModeration{
					ModeratorID: moderatorId,
					Model:       ev.Model,
					IsOk:        ev.Verdict,
					Reason:      ev.Reason,
					TimeAt:      time.Now(),
				},
			}

			// The owner may open a hidden tweet on this device, so its copy is
			// kept, unless its class must never be opened or even held.
			ownerId := authRepo.GetOwner().UserId
			if tweet.Moderation.IsRevealable() {
				if err := tweetRepo.Update(tweet); err != nil {
					log.Errorf("moderation: failed to update tweet: %v", err)
				}
				if err := timelineRepo.SetModeration(ownerId, *ev.ObjectID, *tweet.Moderation); err != nil {
					log.Errorf("moderation: failed to hide tweet in timeline: %v", err)
				}
			}
			if !tweet.Moderation.IsRevealable() {
				if err := tweetRepo.Delete(ev.UserID, *ev.ObjectID); err != nil && !errors.Is(err, database.ErrTweetNotFound) {
					log.Errorf("moderation: failed to delete tweet: %v", err)
				}
				if err := timelineRepo.DeleteTweetFromTimeline(ownerId, *ev.ObjectID); err != nil {
					log.Errorf("moderation: failed to delete timeline: %v", err)
				}
			}
			// The sidecar alone is overwritten by the next refresh of the
			// author's tweets and stops nothing from passing the tweet on.
			if err := tweetRepo.Blocklist(*ev.ObjectID); err != nil {
				log.Errorf("moderation: failed to blocklist tweet: %v", err)
			}

		case domain.ModerationUserType:
			author.Moderation = &domain.UserModeration{
				IsModerated: true,
				Model:       ev.Model,
				IsOk:        bool(ev.Verdict),
				Reason:      ev.Reason,
				TimeAt:      time.Now(),
			}
			if _, err := userRepo.Update(ev.UserID, author); err != nil {
				log.Errorf("moderation: failed to update user: %v", err)
			}
		}

		return event.Accepted, nil
	}
}

// reportMalformedVerdict charges a moderator for a verdict that names
// nothing. Only a verdict whose signature verified gets here: before that
// the named moderator may have had no part in it, and charging then is how
// anyone could frame one.
func reportMalformedVerdict(events warpnet.PeerEmitter, moderatorId string) {
	events.Emit(warpnet.PeerEvent{
		PeerID: moderatorId,
		Type:   warpnet.PeerVerdictMalformed,
		Route:  event.PUBLIC_POST_MODERATION_RESULT,
	})
}

// notifyReporter notifies the reporter, addressed by ReporterID which the
// moderator sets only on the reporter-bound delivery.
func notifyReporter(notifier ModerationNotifier, authRepo ModerationAuthStorer, ev event.ModerationVerdictEvent) {
	if notifier == nil || authRepo == nil || ev.ReporterID == "" {
		return
	}
	owner := authRepo.GetOwner()
	if owner.UserId == "" || owner.UserId != ev.ReporterID {
		return
	}
	if err := notifier.Add(domain.Notification{
		Type:        domain.NotificationModerationType,
		Text:        reportResultText(ev),
		RecepientId: owner.UserId,
	}); err != nil {
		log.Errorf("moderation: notify reporter: %v", err)
	}
}

func reportResultText(ev event.ModerationVerdictEvent) string {
	subject := "content"
	switch ev.Type {
	case domain.ModerationTweetType:
		subject = "tweet"
	case domain.ModerationUserType:
		subject = "profile"
	}
	if bool(ev.Verdict) {
		if ev.Reason != nil && *ev.Reason == event.ModerationReasonUnavailable {
			return fmt.Sprintf("The %s you reported could not be reviewed: the content is unavailable", subject)
		}
		return fmt.Sprintf("The %s you reported was reviewed: no violation found", subject)
	}
	if ev.Reason != nil && *ev.Reason != "" {
		return fmt.Sprintf("The %s you reported was moderated: %s", subject, *ev.Reason)
	}
	return fmt.Sprintf("The %s you reported was moderated", subject)
}
