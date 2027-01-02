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
}

type ModerationUserUpdater interface {
	Get(userId string) (domain.User, error)
	Update(userId string, user domain.User) (domain.User, error)
}

type ModerationTimelelineDeleter interface {
	DeleteTweetFromTimeline(userID, tweetID string) error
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
	timelineRepo ModerationTimelelineDeleter,
	authRepo ModerationAuthStorer,
	events warpnet.PeerEmitter,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.ModerationVerdictEvent]()
	var notified sync.Map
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
		pubKey := warpnet.FromIDToPubKey(warpnet.FromStringToPeerID(ev.ModeratorID))
		if len(pubKey) == 0 {
			log.Warnf("moderation: dropping verdict with malformed moderator id %q", ev.ModeratorID)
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

		if ev.UserID == "" {
			reportMalformedVerdict(events, ev.ModeratorID)
			return nil, ErrNoUserID
		}
		if ev.Type == domain.ModerationTweetType && ev.ObjectID == nil {
			reportMalformedVerdict(events, ev.ModeratorID)
			return nil, ErrNoObjectID
		}

		log.Infof("moderation: result type=%s user=%s result=%t reporter=%s",
			ev.Type.String(), ev.UserID, bool(ev.Verdict), ev.ReporterID)

		owner := authRepo.GetOwner()

		// An OK verdict only informs the reporter and must not touch local
		// state: the moderators cleared the tweet, so it stays in place.
		if bool(ev.Verdict) {
			notifyReporter(notifier, &notified, owner.UserId, *ev)
			return event.Accepted, nil
		}

		author, err := userRepo.Get(ev.UserID)
		if errors.Is(err, database.ErrUserNotFound) {
			// Without the author's NodeId there is nothing to check by.
			return event.Accepted, nil
		}
		if err != nil {
			log.Errorf("moderation: failed to fetch user: %v", err)
			return nil, err
		}

		// A quorum of free keys may still lie, and honest moderators may be
		// shown a fake, so a FAIL needs the text its author's node signed.
		verifier := identity.NewVerifier(author.ListNodeIds()...)
		switch ev.Type {
		case domain.ModerationTweetType:
			signed, err := verifier.VerifyTweet(ev.SignedRecord)
			if err != nil || signed.Id != *ev.ObjectID || signed.UserId != ev.UserID {
				log.Warnf("moderation: dropping verdict from %s: the text is not signed by %s", ev.ModeratorID, ev.UserID)
				return nil, ErrNotWrittenByAuthor
			}
			tweet := domain.Tweet{
				Id:     *ev.ObjectID,
				UserId: ev.UserID,
				Moderation: &domain.TweetModeration{
					ModeratorID: ev.ModeratorID,
					Model:       ev.Model,
					IsOk:        ev.Verdict,
					Reason:      ev.Reason,
					TimeAt:      time.Now(),
				},
			}
			if err := tweetRepo.Update(tweet); err != nil {
				log.Errorf("moderation: failed to update tweet: %v", err)
			}
			if err := timelineRepo.DeleteTweetFromTimeline(owner.UserId, tweet.Id); err != nil {
				log.Errorf("moderation: failed to delete timeline: %v", err)
			}
		case domain.ModerationUserType:
			signed, err := verifier.VerifyProfile(ev.SignedRecord)
			if err != nil || signed.Id != ev.UserID {
				log.Warnf("moderation: dropping verdict from %s: the text is not signed by %s", ev.ModeratorID, ev.UserID)
				return nil, ErrNotWrittenByAuthor
			}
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
		default:
			log.Errorf("moderation handler: unknown event type %s", ev.Type.String())
			return event.Accepted, nil
		}

		notifyReporter(notifier, &notified, owner.UserId, *ev)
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
// moderator sets only on the reporter-bound delivery. The chair and its
// backup may both deliver a verdict, so a repeated one is skipped.
func notifyReporter(
	notifier ModerationNotifier, notified *sync.Map, ownerId string, ev event.ModerationVerdictEvent,
) {
	if ev.ReporterID == "" || ev.ReporterID != ownerId {
		return
	}
	key := ev.Type.String() + "|" + ev.UserID
	if ev.ObjectID != nil {
		key += "|" + *ev.ObjectID
	}
	if _, isDuplicate := notified.LoadOrStore(key, struct{}{}); isDuplicate {
		return
	}
	time.AfterFunc(reporterVerdictWindow, func() { notified.Delete(key) })

	if err := notifier.Add(domain.Notification{
		Type:        domain.NotificationModerationType,
		Text:        reportResultText(ev),
		RecepientId: ownerId,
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
