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

WarpNet is provided "as is" without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package handler

import (
	"errors"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
	"strings"
	"unicode/utf8"
)

const MaxReportReasonLen = 256

var (
	ErrReportNoTargetUser = errors.New("report: empty target_user_id")
	ErrReportNoTargetNode = errors.New("report: empty target_node_id")
	ErrReportNoReason     = errors.New("report: empty reason")
	ErrReportReasonLong   = errors.New("report: reason too long")
	ErrReportNoObjectID   = errors.New("report: empty object_id for tweet")
	ErrReportBadType      = errors.New("report: unsupported moderation object type")
)

type ReportPublisher interface {
	PublishReport(ev event.ReportEvent) error
}

// ReportOwnerStorer is whose report this node files. Publishing stamps the
// node's own owner on it, so only this node's own client may file one.
type ReportOwnerStorer interface {
	GetOwner() domain.Owner
}

type ReportTweetStorer interface {
	Get(userId, tweetId string) (domain.Tweet, error)
}

type ReportUserStorer interface {
	Get(userId string) (domain.User, error)
}

// StreamReportHandler sends the reported object along as its author's node signed
// it, so that node can't show the moderators something else. Without a signed copy
// here the moderators ask that node.
func StreamReportHandler(
	publisher ReportPublisher,
	authRepo ReportOwnerStorer,
	tweetRepo ReportTweetStorer,
	userRepo ReportUserStorer,
) warpnet.WarpHandlerFunc {
	pool := warpnet.NewObjectPool[event.ReportEvent]()
	return func(buf []byte, s warpnet.WarpStream) (any, error) {
		ev := pool.Get()
		defer pool.Release(ev)
		if err := json.Unmarshal(buf, ev); err != nil {
			return nil, err
		}

		if authRepo == nil {
			return nil, warpnet.ErrForeignAuthor
		}
		if err := warpnet.VerifyAuthorship(s, authRepo.GetOwner().NodeId); err != nil {
			return nil, err
		}

		sanitizeReport(ev)

		if err := validateReport(*ev); err != nil {
			return nil, err
		}

		switch ev.Type {
		case domain.ModerationTweetType:
			tweet, err := tweetRepo.Get(ev.TargetUserID, *ev.ObjectID)
			if err != nil {
				log.Debugf("report: no copy of tweet %s: %v", *ev.ObjectID, err)
			}
			ev.SignedRecord = tweet.SignedRecord
		case domain.ModerationUserType:
			user, err := userRepo.Get(ev.TargetUserID)
			if err != nil {
				log.Debugf("report: no copy of user %s: %v", ev.TargetUserID, err)
			}
			ev.SignedRecord = user.SignedRecord
		}

		if err := publisher.PublishReport(*ev); err != nil {
			log.Errorf("report: publish: %v", err)
			return nil, err
		}
		log.Infof("report: published type=%s target_user=%s reason=%q",
			ev.Type.String(), ev.TargetUserID, ev.Reason)
		return event.Accepted, nil
	}
}

func sanitizeReport(ev *event.ReportEvent) {
	if ev == nil {
		return
	}
	ev.Reason = strings.TrimSpace(ev.Reason)
	if ev.ObjectID != nil {
		trimmed := strings.TrimSpace(*ev.ObjectID)
		ev.ObjectID = &trimmed
	}
}

func validateReport(ev event.ReportEvent) error {
	if ev.TargetUserID == "" {
		return ErrReportNoTargetUser
	}
	if ev.TargetNodeID == "" {
		return ErrReportNoTargetNode
	}
	if ev.Reason == "" {
		return ErrReportNoReason
	}
	// Runes, not bytes: a reason written in Cyrillic or carrying emoji costs
	// two to four bytes per character, so a byte limit would cut it short of
	// the 256 characters the UI composes.
	if utf8.RuneCountInString(ev.Reason) > MaxReportReasonLen {
		return ErrReportReasonLong
	}
	switch ev.Type {
	case domain.ModerationTweetType:
		if ev.ObjectID == nil || *ev.ObjectID == "" {
			return ErrReportNoObjectID
		}
	case domain.ModerationUserType:
		// object_id is optional / unused for user reports
	default:
		// Reply / image reports are not wired end-to-end yet.
		return ErrReportBadType
	}
	return nil
}
