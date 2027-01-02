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

package moderator

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/moderator/audit"
	"github.com/Warp-net/warpnet/cmd/node/moderator/isolation"
	"github.com/Warp-net/warpnet/cmd/node/moderator/round"
	"github.com/Warp-net/warpnet/cmd/node/moderator/vote"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/retrier"
	log "github.com/sirupsen/logrus"
)

const (
	ErrModeratorInitFailed warpnet.WarpError = "moderator: failed to init engine"
	ErrFetchFailed         warpnet.WarpError = "moderator: fetch failed"
	ErrTargetUnreachable   warpnet.WarpError = "moderator: target node unreachable"

	fetchAttempts   = 3
	fetchRetryDelay = 3 * time.Second
)

var supportedModel = struct {
	Model domain.ModelType
	Path  string
}{
	domain.LLAMAGuard3,
	"Llama-Guard-3-1B-Q4_K_M.gguf",
}

type Engine interface {
	Moderate(content string) (bool, string, error)
	Close()
}

// build constrained
var (
	engine          Engine
	engineReadyChan = make(chan struct{}, 1)
)

type ModeratorNode interface {
	Node() warpnet.P2PNode
	ID() warpnet.WarpPeerID
	NodeInfo() warpnet.NodeInfo
	GenericStream(nodeIdStr string, path stream.WarpRoute, data any) (_ []byte, err error)
}

type Publisher interface {
	PublishUpdateToFollowers(ownerId, dest string, body any) (err error)
}

// ReportSubscriber is the slice of the moderator pubsub the Moderator
// needs. It hands out one ReportEvent per gossip message.
type ReportSubscriber interface {
	SubscribeReports(h func(ev event.ReportEvent) error) error
}

// VoteExchange carries the per-round moderator votes over gossip.
type VoteExchange interface {
	PublishVote(ev vote.Event) error
	SubscribeVotes(h func(ev vote.Event) error) error
}

// Moderator runs entirely report-driven: there is no peer-scanning loop.
// Every report opens a vote round shared by all moderators listening on
// ReportsTopic. The Moderator owns the side effects — running the engine,
// gossip, reporter notification, isolation — and hands the protocol itself
// (who votes, when, who finalizes) to the rounds it opens; it implements
// roundHost so a round can reach back for exactly those effects and
// nothing else.
type Moderator struct {
	ctx       context.Context
	node      ModeratorNode
	sub       ReportSubscriber
	votes     VoteExchange
	isolation *isolation.IsolationProtocol
	privKey   ed25519.PrivateKey

	retrier retrier.Retrier
	rounds  *round.Registry

	// Audit: this node spot-checks its peers, and answers theirs. The
	// corpus is filled from decided rounds, so it holds only content the
	// network has already ruled on.
	auditor *audit.Auditor
	ledger  *audit.Ledger
	corpus  *audit.Corpus

	// events is what this moderator saw its peers do: the nodes it ruled
	// against, and the moderators the audit found wanting.
	events warpnet.PeerEmitter

	judgedMx sync.Mutex
	judged   map[string]string

	isClosed *atomic.Bool
}

func NewModerator(
	ctx context.Context,
	node ModeratorNode,
	pub Publisher,
	sub ReportSubscriber,
	votes VoteExchange,
	privKey ed25519.PrivateKey,
) (*Moderator, error) {
	events := warpnet.NewPeerEmitter()
	m := &Moderator{
		ctx:      ctx,
		node:     node,
		sub:      sub,
		votes:    votes,
		privKey:  privKey,
		events:   events,
		retrier:  retrier.New(fetchRetryDelay, fetchAttempts, retrier.FixedBackoff),
		ledger:   audit.NewLedger(events),
		corpus:   audit.NewCorpus(),
		judged:   make(map[string]string, judgedCapacity),
		isClosed: new(atomic.Bool),
	}
	m.isolation = isolation.NewIsolationProtocol(pub, privKey)
	m.rounds = round.NewRegistry(m.selfID(), m, round.DefaultSchedule())
	m.auditor = audit.NewAuditor(
		m.selfID(),
		audit.NewStreamChallenger(node),
		m.ledger,
		m.corpus,
		rand.New(rand.NewSource(time.Now().UnixNano())), //nolint:gosec // audit sampling, not crypto
	)
	return m, nil
}

func (m *Moderator) Start() error {
	if m == nil {
		panic("moderator: nil")
	}

	log.Infoln("moderator: wait engine init...")

	engineReadyChan <- struct{}{}
	<-engineReadyChan
	if engine == nil {
		return ErrModeratorInitFailed
	}

	log.Infoln("moderator: engine is running")

	if err := m.sub.SubscribeReports(m.handleReport); err != nil {
		return fmt.Errorf("moderator: subscribe reports: %w", err)
	}
	if err := m.votes.SubscribeVotes(m.handleVote); err != nil {
		return fmt.Errorf("moderator: subscribe votes: %w", err)
	}

	go m.runAudits()

	log.Infoln("moderator: started")
	return nil
}

// Event is what this moderator concluded about its peers: the verdicts it
// carried, and what the audit made of the other moderators.
func (m *Moderator) Event() <-chan warpnet.PeerEvent {
	if m == nil {
		return nil
	}
	return m.events
}

func (m *Moderator) Close() {
	m.isClosed.Store(true)
	m.rounds.StopAll()

	if engine != nil {
		engine.Close()
	}
}

func (m *Moderator) handleReport(ev event.ReportEvent) error {
	if m.isClosed.Load() {
		return nil
	}

	// %q quotes and escapes control characters so a reason like
	// "spam\nfake log line" can't inject log noise.
	objectID := ""
	if ev.ObjectID != nil {
		objectID = *ev.ObjectID
	}
	log.Infof("moderator: report received type=%s target_user=%s target_node=%s object_id=%s reason=%q",
		ev.Type.String(), ev.TargetUserID, ev.TargetNodeID, objectID, ev.Reason)

	switch ev.Type {
	case domain.ModerationTweetType:
		if ev.ObjectID == nil || *ev.ObjectID == "" {
			log.Warn("moderator: tweet report missing object_id")
			return nil
		}
	case domain.ModerationUserType:
	default:
		// ValidateReport already rejects unsupported types; this
		// branch is defensive in case the allowlist grows later.
		return nil
	}

	m.rounds.Open(ev)
	return nil
}

// handleVote feeds gossip traffic into the round it belongs to: a vote is
// counted, a Final announcement ends the round here.
func (m *Moderator) handleVote(ev vote.Event) error {
	if m.isClosed.Load() {
		return nil
	}
	if ev.ReportID == "" || ev.ModeratorID == "" {
		return nil
	}
	if ev.Final {
		// Only file the quorum's verdict as an audit reference once the
		// announcement is honored: a forged Final from a non-voter must not
		// relabel this node's judged text.
		if m.rounds.MarkFinalized(ev.ReportID, ev.ModeratorID) {
			m.fileReference(ev.ReportID, ev.Result)
		}
		return nil
	}
	m.rounds.AddVote(ev)
	return nil
}

func (m *Moderator) selfID() string { return m.node.ID().String() }

// Broadcast implements round.Participant.
func (m *Moderator) Broadcast(v vote.Event) error {
	return m.votes.PublishVote(v)
}

// Vote implements round.Participant: it runs the engine over the reported
// object and returns this moderator's finished vote. The bool is false
// when the report is unusable and no vote should be cast at all.
func (m *Moderator) Vote(reportID string, rep event.ReportEvent) (vote.Event, bool, error) {
	var (
		a   assessment
		ok  bool
		err error
	)
	switch rep.Type {
	case domain.ModerationTweetType:
		a, ok, err = m.assessTweetReport(rep)
	case domain.ModerationUserType:
		a, ok, err = m.assessUserReport(rep)
	default:
		return vote.Event{}, false, nil
	}
	if err != nil || !ok {
		return vote.Event{}, false, err
	}
	// Hold the judged text until the round decides: whatever the quorum
	// concludes turns it into an audit reference.
	m.holdJudged(reportID, a.text)

	own := a.vote
	own.ReportID = reportID
	own.Type = rep.Type
	own.ModeratorID = m.selfID()
	subject := event.ModerationVerdictEvent{
		Type: rep.Type, UserID: own.UserID, ObjectID: own.ObjectID, SignedRecord: own.SignedRecord,
	}
	own.Signature = subject.SignVote(m.privKey, own.ModeratorID, own.Result)
	return own, true, nil
}

// notifyReporter re-sends the verdict to the reporter's node on the same
// route as the broadcast, but with ReporterID set so it notifies them.
// Unlike the followers broadcast (FAIL-only, shadow-ban), the reporter is
// told about both outcomes — silence on an OK verdict reads as "the report
// was lost". Best-effort: a delivery failure must not abort moderation.
func (m *Moderator) notifyReporter(rep event.ReportEvent, outcome vote.Event, votes []event.VerdictVote) {
	if rep.ReporterNodeID == "" || rep.ReporterID == "" {
		return
	}
	verdictEvent := (event.ModerationVerdictEvent{
		Type:         rep.Type,
		Verdict:      outcome.Result,
		Reason:       outcome.Reason,
		Model:        supportedModel.Model,
		UserID:       outcome.UserID,
		ObjectID:     outcome.ObjectID,
		ModeratorID:  m.selfID(),
		ReporterID:   rep.ReporterID,
		Votes:        votes,
		SignedRecord: outcome.SignedRecord,
	}).Signed(m.privKey)
	if _, err := m.node.GenericStream(
		rep.ReporterNodeID,
		event.PUBLIC_POST_MODERATION_RESULT,
		verdictEvent,
	); err != nil {
		log.Warnf("moderator: notify reporter %s: %v", rep.ReporterNodeID, err)
	}
}

// assessment is what this moderator made of a reported object: the vote
// it will cast, plus the text the engine actually judged. The text is kept
// so a decided round can file it as an audit reference.
type assessment struct {
	vote vote.Event
	text string
}

// unavailableVote is the vote for content that could not be reviewed: an
// OK (no-op) result with a sentinel reason the reporter recognises. It
// carries no text: nothing was judged, so there is nothing to reference.
func unavailableVote(objectID *domain.ID, userID domain.ID) assessment {
	reason := event.ModerationReasonUnavailable
	return assessment{vote: vote.Event{
		Result: domain.OK, Reason: &reason, ObjectID: objectID, UserID: userID,
	}}
}

// fetch pulls an object off the target node through the retrier. An
// application error envelope counts as a retryable failure: a node that
// answers "not found" while it is still syncing deserves the remaining
// attempts, and the envelope must never reach the caller's json.Unmarshal
// as if it were the object itself.
func (m *Moderator) fetch(nodeID string, route stream.WarpRoute, payload any) ([]byte, error) {
	var (
		data       []byte
		isAnswered bool
	)
	err := m.retrier.Try(m.ctx, func() error {
		resp, err := m.node.GenericStream(nodeID, route, payload)
		if err != nil {
			return err
		}
		isAnswered = true
		var respErr event.ResponseError
		if json.Unmarshal(resp, &respErr) == nil && respErr.Message != "" {
			return fmt.Errorf("%w: %s", ErrFetchFailed, respErr.Message)
		}
		data = resp
		return nil
	})
	if err != nil && !isAnswered {
		return nil, fmt.Errorf("%w: %w", ErrTargetUnreachable, err)
	}
	return data, err
}

// assessTweetReport judges only a text the target node signed: the reporter names
// that node, so its word about somebody else's tweet is worth nothing. The member
// that gets the verdict checks that the node is the author's.
func (m *Moderator) assessTweetReport(ev event.ReportEvent) (assessment, bool, error) {
	if ev.ObjectID == nil || *ev.ObjectID == "" {
		log.Warn("moderator: tweet report missing object_id")
		return assessment{}, false, nil
	}

	verifier := identity.NewVerifier(ev.TargetNodeID)
	signedRecord := ev.SignedRecord
	tweet, err := verifier.VerifyTweet(signedRecord)
	if err != nil {
		data, err := m.fetch(
			ev.TargetNodeID,
			event.PUBLIC_GET_TWEET,
			event.GetTweetEvent{TweetId: *ev.ObjectID, UserId: ev.TargetUserID},
		)
		if errors.Is(err, ErrTargetUnreachable) {
			// A node that never answered may well answer another moderator; an
			// OK vote from one that saw nothing would outvote those that did.
			log.Warnf("moderator: fetch tweet %s: %v", *ev.ObjectID, err)
			return assessment{}, false, nil
		}
		if err != nil {
			log.Warnf("moderator: fetch tweet %s from node %s failed: %v", *ev.ObjectID, ev.TargetNodeID, err)
			return unavailableVote(ev.ObjectID, ev.TargetUserID), true, nil
		}

		var fetchedTweet domain.Tweet
		if err := json.Unmarshal(data, &fetchedTweet); err != nil {
			return assessment{}, false, fmt.Errorf("moderator: unmarshal tweet: %w", err)
		}
		signedRecord = fetchedTweet.SignedRecord
		tweet, err = verifier.VerifyTweet(signedRecord)
		if err != nil {
			log.Warnf("moderator: tweet %s from node %s: %v", *ev.ObjectID, ev.TargetNodeID, err)
			return unavailableVote(ev.ObjectID, ev.TargetUserID), true, nil
		}
	}
	if tweet.Id != *ev.ObjectID || tweet.UserId != ev.TargetUserID {
		log.Warnf("moderator: node %s signed another tweet than the reported %s", ev.TargetNodeID, *ev.ObjectID)
		return unavailableVote(ev.ObjectID, ev.TargetUserID), true, nil
	}
	if tweet.Text == "" {
		log.Infof("moderator: tweet %s has no text to moderate", tweet.Id)
		return unavailableVote(&tweet.Id, tweet.UserId), true, nil
	}

	ok, reason, err := engine.Moderate(tweet.Text)
	if err != nil {
		return assessment{}, false, fmt.Errorf("moderator: process tweet: %w", err)
	}
	log.Infof("moderator: tweet verdict tweet=%s ok=%t", tweet.Id, ok)
	return assessment{
		vote: vote.Event{
			Result:       domain.ModerationResult(ok),
			Reason:       &reason,
			ObjectID:     &tweet.Id,
			UserID:       tweet.UserId,
			SignedRecord: signedRecord,
		},
		text: tweet.Text,
	}, true, nil
}

func (m *Moderator) assessUserReport(ev event.ReportEvent) (assessment, bool, error) {
	verifier := identity.NewVerifier(ev.TargetNodeID)
	signedRecord := ev.SignedRecord
	user, err := verifier.VerifyProfile(signedRecord)
	if err != nil {
		data, err := m.fetch(
			ev.TargetNodeID,
			event.PUBLIC_GET_USER,
			event.GetUserEvent{UserId: ev.TargetUserID},
		)
		if errors.Is(err, ErrTargetUnreachable) {
			log.Warnf("moderator: fetch user %s: %v", ev.TargetUserID, err)
			return assessment{}, false, nil
		}
		if err != nil {
			log.Warnf("moderator: fetch user %s from node %s failed: %v", ev.TargetUserID, ev.TargetNodeID, err)
			return unavailableVote(nil, ev.TargetUserID), true, nil
		}

		var fetchedUser domain.User
		if err := json.Unmarshal(data, &fetchedUser); err != nil {
			return assessment{}, false, fmt.Errorf("moderator: unmarshal user: %w", err)
		}
		signedRecord = fetchedUser.SignedRecord
		user, err = verifier.VerifyProfile(signedRecord)
		if err != nil {
			log.Warnf("moderator: user %s from node %s: %v", ev.TargetUserID, ev.TargetNodeID, err)
			return unavailableVote(nil, ev.TargetUserID), true, nil
		}
	}
	if user.Id != ev.TargetUserID {
		log.Warnf("moderator: node %s signed another user than the reported %s", ev.TargetNodeID, ev.TargetUserID)
		return unavailableVote(nil, ev.TargetUserID), true, nil
	}

	text := buildProfileText(user)
	if text == "" {
		log.Warn("moderator: empty profile text")
		return unavailableVote(nil, user.Id), true, nil
	}

	ok, reason, err := engine.Moderate(text)
	if err != nil {
		return assessment{}, false, fmt.Errorf("moderator: process user: %w", err)
	}
	log.Infof("moderator: user verdict user=%s ok=%t", user.Id, ok)
	return assessment{
		vote: vote.Event{
			Result: domain.ModerationResult(ok), Reason: &reason, UserID: user.Id, SignedRecord: signedRecord,
		},
		text: text,
	}, true, nil
}

// Decided implements round.Participant: it delivers the agreed verdict to
// the reporter and, on FAIL, runs the isolation broadcast. Shadow-ban: only
// bad verdicts go on the followers broadcast. Called by the round that
// picked this node to carry the decision — as chair, or as the backup that
// took over.
func (m *Moderator) Decided(rep event.ReportEvent, outcome vote.Event, votes []event.VerdictVote) {
	m.fileReference(rep.ReportID(), outcome.Result)
	m.notifyReporter(rep, outcome, votes)

	if bool(outcome.Result) {
		return
	}

	// The quorum upheld the report, and this node is the one carrying the
	// decision, so the offending node is charged once: by the moderator
	// that judged it, not by every node the verdict reaches.
	m.events.Emit(warpnet.PeerEvent{
		PeerID: rep.TargetNodeID,
		Type:   warpnet.PeerModerationUpheld,
	})

	switch rep.Type {
	case domain.ModerationTweetType:
		if outcome.ObjectID == nil {
			return
		}
		m.isolation.IsolateTweet(
			&domain.Tweet{Id: *outcome.ObjectID, UserId: outcome.UserID, SignedRecord: outcome.SignedRecord},
			&domain.TweetModeration{
				ModeratorID: m.selfID(),
				Model:       supportedModel.Model,
				IsOk:        domain.FAIL,
				Reason:      outcome.Reason,
				TimeAt:      time.Now(),
			},
			votes,
		)
	case domain.ModerationUserType:
		m.isolation.IsolateUser(
			m.selfID(),
			&domain.User{Id: outcome.UserID, SignedRecord: outcome.SignedRecord},
			&domain.UserModeration{
				IsModerated: true,
				Model:       supportedModel.Model,
				IsOk:        false,
				Reason:      outcome.Reason,
				TimeAt:      time.Now(),
			},
			votes,
		)
	}
}

func buildProfileText(u domain.User) string {
	parts := []string{u.Username, u.Bio}
	if u.Website != nil {
		parts = append(parts, *u.Website)
	}

	keys := make([]string, 0, len(u.Metadata))
	for k := range u.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, k+": "+u.Metadata[k])
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}
