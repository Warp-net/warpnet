//nolint:all
package handler

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
)

// moderatorTestKey returns a deterministic moderator identity whose peer id
// embeds the pubkey, the way real node ids do.
func moderatorTestKey(t *testing.T, seed string) (ed25519.PrivateKey, string) {
	t.Helper()
	priv, err := security.GenerateKeyFromSeed([]byte(seed))
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	id, err := warpnet.IDFromPublicKey(priv.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatalf("derive peer id: %v", err)
	}
	return priv, id.String()
}

// signedResult stamps a verdict with a valid moderator identity, a quorum
// of agreeing votes and the chair signature, the way a moderator ships one.
func signedResult(t *testing.T, ev event.ModerationVerdictEvent) []byte {
	t.Helper()
	return withVotes(t, ev, "moderation-handler-test", "voter-1", "voter-2")
}

// withVotes signs the verdict as the first voter after attaching one
// agreeing vote per voter seed.
func withVotes(t *testing.T, ev event.ModerationVerdictEvent, voterSeeds ...string) []byte {
	t.Helper()
	return withDissent(t, ev, nil, voterSeeds...)
}

// withDissent is withVotes where the voters listed in dissent vote
// against the verdict.
func withDissent(t *testing.T, ev event.ModerationVerdictEvent, dissent map[string]bool, voterSeeds ...string) []byte {
	t.Helper()
	ev.Votes = nil
	if ev.SignedRecord == nil && !bool(ev.Verdict) {
		ev.SignedRecord = signModerated(t, ev, "author")
	}
	for _, seed := range voterSeeds {
		ev.Votes = append(ev.Votes, voteFor(t, ev, seed, ev.Verdict != domain.ModerationResult(dissent[seed])))
	}
	priv, id := moderatorTestKey(t, voterSeeds[0])
	ev.ModeratorID = id
	return marshal(t, ev.Signed(priv))
}

// signModerated signs the object ev is about the way the node of signerSeed does.
func signModerated(t *testing.T, ev event.ModerationVerdictEvent, signerSeed string) *domain.SignedRecord {
	t.Helper()
	priv, _ := moderatorTestKey(t, signerSeed)
	signer := identity.NewSigner(priv)
	record, err := signer.SignProfile(domain.User{Id: ev.UserID, Username: "troll"})
	if ev.Type == domain.ModerationTweetType && ev.ObjectID != nil {
		record, err = signer.SignTweet(domain.Tweet{Id: *ev.ObjectID, UserId: ev.UserID, Text: "moderated text"})
	}
	if err != nil {
		t.Fatalf("sign the moderated object: %v", err)
	}
	return record
}

// newModeratedAuthor is a user on the node that signs in signModerated.
func newModeratedAuthor(userId string) domain.User {
	priv, err := security.GenerateKeyFromSeed([]byte("author"))
	if err != nil {
		panic(err)
	}
	nodeIds, err := identity.ListNodeIds(priv)
	if err != nil {
		panic(err)
	}
	return domain.User{Id: userId, NodeId: nodeIds[0]}
}

func voteFor(t *testing.T, ev event.ModerationVerdictEvent, seed string, result domain.ModerationResult) event.VerdictVote {
	t.Helper()
	priv, id := moderatorTestKey(t, seed)
	return event.VerdictVote{ModeratorID: id, Result: result, Signature: ev.SignVote(priv, id, result)}
}

type stubModerationNotifier struct {
	addFn func(not domain.Notification) error
}

func (s stubModerationNotifier) Add(not domain.Notification) error {
	if s.addFn != nil {
		return s.addFn(not)
	}
	return nil
}

type stubModerationTweetUpdater struct {
	updateFn    func(tweet domain.Tweet) error
	deleteFn    func(userID, tweetID string) error
	blocklistFn func(tweetId string) error
}

func (s stubModerationTweetUpdater) Delete(userID, tweetID string) error {
	if s.deleteFn != nil {
		return s.deleteFn(userID, tweetID)
	}
	return nil
}

func (s stubModerationTweetUpdater) Blocklist(tweetId string) error {
	if s.blocklistFn != nil {
		return s.blocklistFn(tweetId)
	}
	return nil
}

func (s stubModerationTweetUpdater) Update(tweet domain.Tweet) error {
	if s.updateFn != nil {
		return s.updateFn(tweet)
	}
	return nil
}

type stubModerationUserUpdater struct {
	getFn    func(userId string) (domain.User, error)
	updateFn func(userId string, user domain.User) (domain.User, error)
}

func (s stubModerationUserUpdater) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return newModeratedAuthor(userId), nil
}

func (s stubModerationUserUpdater) Update(userId string, user domain.User) (domain.User, error) {
	if s.updateFn != nil {
		return s.updateFn(userId, user)
	}
	return user, nil
}

type stubModerationTimelineDeleter struct {
	setFn    func(userId, tweetId string, moderation domain.TweetModeration) error
	deleteFn func(userID, tweetID string) error
}

func (s stubModerationTimelineDeleter) DeleteTweetFromTimeline(userID, tweetID string) error {
	if s.deleteFn != nil {
		return s.deleteFn(userID, tweetID)
	}
	return nil
}

func (s stubModerationTimelineDeleter) SetModeration(userId, tweetId string, moderation domain.TweetModeration) error {
	if s.setFn != nil {
		return s.setFn(userId, tweetId, moderation)
	}
	return nil
}

func TestStreamModerationResultHandler(t *testing.T) {
	owner := "owner-1"
	tweetId := "tweet-1"
	target := "target-1"
	hate := "Hate"

	mkHandler := func(
		notifier stubModerationNotifier,
		tweets stubModerationTweetUpdater,
		users stubModerationUserUpdater,
		timeline stubModerationTimelineDeleter,
	) func([]byte, interface{}) (any, error) {
		h := StreamModerationResultHandler(
			notifier, tweets, users, timeline, stubAuth{owner: domain.Owner{UserId: owner}}, nil,
		)
		return func(buf []byte, _ interface{}) (any, error) { return h(buf, s{}) }
	}

	t.Run("invalid payload", func(t *testing.T) {
		h := mkHandler(stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{}, stubModerationTimelineDeleter{})
		_, err := h([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	// mustNotTouchState wires stubs that fail the test on any write or
	// notification: a rejected verdict must leave the node untouched.
	mustNotTouchState := func(t *testing.T) func([]byte, interface{}) (any, error) {
		t.Helper()
		return mkHandler(
			stubModerationNotifier{addFn: func(domain.Notification) error {
				t.Fatal("rejected verdict must not notify anyone")
				return nil
			}},
			stubModerationTweetUpdater{updateFn: func(domain.Tweet) error {
				t.Fatal("rejected verdict must not update tweets")
				return nil
			}},
			stubModerationUserUpdater{updateFn: func(_ string, u domain.User) (domain.User, error) {
				t.Fatal("rejected verdict must not update users")
				return u, nil
			}},
			stubModerationTimelineDeleter{deleteFn: func(_, _ string) error {
				t.Fatal("rejected verdict must not touch the timeline")
				return nil
			}},
		)
	}

	t.Run("unsigned verdict is dropped", func(t *testing.T) {
		h := mustNotTouchState(t)
		_, id := moderatorTestKey(t, "moderation-handler-test")
		_, err := h(marshal(t, event.ModerationVerdictEvent{
			Type:        domain.ModerationTweetType,
			ObjectID:    &tweetId,
			UserID:      "offender",
			Verdict:     domain.FAIL,
			ModeratorID: id,
			ReporterID:  owner,
		}), nil)
		if !errors.Is(err, ErrBadModeratorSignature) {
			t.Fatalf("expected ErrBadModeratorSignature, got: %v", err)
		}
	})

	t.Run("verdict with malformed moderator id is dropped", func(t *testing.T) {
		h := mustNotTouchState(t)
		_, err := h(marshal(t, event.ModerationVerdictEvent{
			Type:        domain.ModerationTweetType,
			ObjectID:    &tweetId,
			UserID:      "offender",
			Verdict:     domain.FAIL,
			ModeratorID: "not-a-peer-id",
		}), nil)
		if !errors.Is(err, ErrNoModeratorID) {
			t.Fatalf("expected ErrNoModeratorID, got: %v", err)
		}
	})

	t.Run("tampered verdict is dropped", func(t *testing.T) {
		h := mustNotTouchState(t)
		priv, id := moderatorTestKey(t, "moderation-handler-test")
		ev := event.ModerationVerdictEvent{
			Type:        domain.ModerationTweetType,
			ObjectID:    &tweetId,
			UserID:      "offender",
			Verdict:     domain.OK,
			ModeratorID: id,
			TimeAt:      time.Now().UTC(),
		}
		ev = ev.Signed(priv)
		ev.Verdict = domain.FAIL // flip after signing
		_, err := h(marshal(t, ev), nil)
		if !errors.Is(err, ErrBadModeratorSignature) {
			t.Fatalf("expected ErrBadModeratorSignature, got: %v", err)
		}
	})

	t.Run("verdict signed by an impostor key is dropped", func(t *testing.T) {
		h := mustNotTouchState(t)
		impostor, _ := moderatorTestKey(t, "impostor")
		_, claimedID := moderatorTestKey(t, "moderation-handler-test")
		ev := event.ModerationVerdictEvent{
			Type:        domain.ModerationTweetType,
			ObjectID:    &tweetId,
			UserID:      "offender",
			Verdict:     domain.FAIL,
			ModeratorID: claimedID, // claims someone else's identity
			TimeAt:      time.Now().UTC(),
		}
		ev = ev.Signed(impostor)
		_, err := h(marshal(t, ev), nil)
		if !errors.Is(err, ErrBadModeratorSignature) {
			t.Fatalf("expected ErrBadModeratorSignature, got: %v", err)
		}
	})

	// A verdict is the moderator's own words only once its signature
	// verifies; what it says after that is its own to answer for.
	t.Run("a signed verdict that names nothing charges the moderator", func(t *testing.T) {
		events := warpnet.NewPeerEmitter()
		_, moderatorId := moderatorTestKey(t, "moderation-handler-test")
		h := StreamModerationResultHandler(
			stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{},
			stubModerationTimelineDeleter{}, stubAuth{owner: domain.Owner{UserId: owner}}, events,
		)

		_, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type: domain.ModerationTweetType, UserID: owner,
		}), s{})
		if !errors.Is(err, ErrNoObjectID) {
			t.Fatalf("expected ErrNoObjectID, got: %v", err)
		}

		select {
		case ev := <-events:
			if ev.PeerID != moderatorId {
				t.Fatalf("charged %s, want the moderator that signed it %s", ev.PeerID, moderatorId)
			}
			if ev.Type != warpnet.PeerVerdictMalformed {
				t.Fatalf("charged %s, want %s", ev.Type, warpnet.PeerVerdictMalformed)
			}
		default:
			t.Fatal("a malformed verdict must cost its moderator something")
		}
	})

	// Before the signature verifies the named moderator may have had no
	// part in the verdict, so charging it is how anyone could frame one.
	t.Run("a forged verdict charges nobody", func(t *testing.T) {
		events := warpnet.NewPeerEmitter()
		impostor, err := security.GenerateKeyFromSeed([]byte("impostor"))
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		_, moderatorId := moderatorTestKey(t, "moderation-handler-test")
		h := StreamModerationResultHandler(
			stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{},
			stubModerationTimelineDeleter{}, stubAuth{owner: domain.Owner{UserId: owner}}, events,
		)

		ev := event.ModerationVerdictEvent{Type: domain.ModerationTweetType, UserID: owner}
		ev.ModeratorID = moderatorId
		if _, err := h(marshal(t, ev.Signed(impostor)), s{}); !errors.Is(err, ErrBadModeratorSignature) {
			t.Fatalf("expected ErrBadModeratorSignature, got: %v", err)
		}

		select {
		case charged := <-events:
			t.Fatalf("a forged verdict charged %s", charged.PeerID)
		default:
		}
	})

	failVerdict := func() event.ModerationVerdictEvent {
		return event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.FAIL,
			ReporterID: owner,
			Reason:     &hate,
		}
	}
	expectNoQuorum := func(t *testing.T, buf []byte) {
		t.Helper()
		if _, err := mustNotTouchState(t)(buf, nil); err == nil || err.Error() != event.ErrVerdictNoQuorum {
			t.Fatalf("expected ErrVerdictNoQuorum, got: %v", err)
		}
	}

	// A fresh keypair is free: a verdict signed by its own throwaway key is
	// exactly what anyone on the followers topic can produce.
	t.Run("self-signed verdict without votes is dropped", func(t *testing.T) {
		priv, id := moderatorTestKey(t, "self-appointed")
		ev := failVerdict()
		ev.ModeratorID = id
		expectNoQuorum(t, marshal(t, ev.Signed(priv)))
	})

	t.Run("self-signed verdict with its own vote is dropped", func(t *testing.T) {
		expectNoQuorum(t, withVotes(t, failVerdict(), "self-appointed"))
	})

	t.Run("sub-quorum of votes is dropped", func(t *testing.T) {
		expectNoQuorum(t, withVotes(t, failVerdict(), "voter-a", "voter-b"))
	})

	t.Run("FAIL carried by a minority of votes is dropped", func(t *testing.T) {
		dissent := map[string]bool{"voter-b": true, "voter-c": true}
		expectNoQuorum(t, withDissent(t, failVerdict(), dissent, "voter-a", "voter-b", "voter-c"))
	})

	t.Run("duplicate voters are counted once", func(t *testing.T) {
		expectNoQuorum(t, withVotes(t, failVerdict(), "voter-a", "voter-a", "voter-a"))
	})

	t.Run("vote not signed by its voter is not counted", func(t *testing.T) {
		ev := failVerdict()
		forged := voteFor(t, ev, "impostor", domain.FAIL)
		_, forged.ModeratorID = moderatorTestKey(t, "voter-c")
		ev.Votes = []event.VerdictVote{
			voteFor(t, ev, "voter-a", domain.FAIL),
			voteFor(t, ev, "voter-b", domain.FAIL),
			forged,
		}
		priv, id := moderatorTestKey(t, "voter-a")
		ev.ModeratorID = id
		expectNoQuorum(t, marshal(t, ev.Signed(priv)))
	})

	t.Run("votes on another tweet are not counted", func(t *testing.T) {
		ev := failVerdict()
		other := ev
		otherTweet := "tweet-2"
		other.ObjectID = &otherTweet
		for _, seed := range []string{"voter-a", "voter-b", "voter-c"} {
			ev.Votes = append(ev.Votes, voteFor(t, other, seed, domain.FAIL))
		}
		priv, id := moderatorTestKey(t, "voter-a")
		ev.ModeratorID = id
		expectNoQuorum(t, marshal(t, ev.Signed(priv)))
	})

	t.Run("OK verdict without a quorum does not notify the reporter", func(t *testing.T) {
		ev := failVerdict()
		ev.Verdict = domain.OK
		expectNoQuorum(t, withVotes(t, ev, "self-appointed"))
	})

	t.Run("votes on another text are not counted", func(t *testing.T) {
		ev := failVerdict()
		ev.SignedRecord = signModerated(t, ev, "author")
		for _, seed := range []string{"voter-a", "voter-b", "voter-c"} {
			ev.Votes = append(ev.Votes, voteFor(t, ev, seed, domain.FAIL))
		}
		otherText := *ev.SignedRecord
		otherText.Body += " "
		ev.SignedRecord = &otherText
		priv, id := moderatorTestKey(t, "voter-a")
		ev.ModeratorID = id
		expectNoQuorum(t, marshal(t, ev.Signed(priv)))
	})

	expectNotWrittenByAuthor := func(t *testing.T, ev event.ModerationVerdictEvent) {
		t.Helper()
		_, err := mustNotTouchState(t)(signedResult(t, ev), nil)
		if !errors.Is(err, ErrNotWrittenByAuthor) {
			t.Fatalf("expected ErrNotWrittenByAuthor, got: %v", err)
		}
	}

	t.Run("quorum on a tweet another node signed for the user is dropped", func(t *testing.T) {
		ev := failVerdict()
		ev.SignedRecord = signModerated(t, ev, "attacker")
		expectNotWrittenByAuthor(t, ev)
	})

	t.Run("quorum on a profile another node signed for the user is dropped", func(t *testing.T) {
		ev := failVerdict()
		ev.Type, ev.ObjectID = domain.ModerationUserType, nil
		ev.SignedRecord = signModerated(t, ev, "attacker")
		expectNotWrittenByAuthor(t, ev)
	})

	t.Run("quorum on another tweet of the author is dropped", func(t *testing.T) {
		ev := failVerdict()
		otherTweet := "tweet-2"
		signed := ev
		signed.ObjectID = &otherTweet
		ev.SignedRecord = signModerated(t, signed, "author")
		expectNotWrittenByAuthor(t, ev)
	})

	t.Run("quorum without a signed text is dropped", func(t *testing.T) {
		ev := failVerdict()
		ev.SignedRecord = &domain.SignedRecord{}
		expectNotWrittenByAuthor(t, ev)
	})

	t.Run("text signed before the author's NodeId changed is applied", func(t *testing.T) {
		tweetUpdated := false
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{updateFn: func(domain.Tweet) error {
				tweetUpdated = true
				return nil
			}},
			stubModerationUserUpdater{getFn: func(userId string) (domain.User, error) {
				user := newModeratedAuthor(userId)
				user.NodeIdChanges = []domain.NodeIdChange{{From: user.NodeId, To: "new-node"}}
				user.NodeId = "new-node"
				return user, nil
			}},
			stubModerationTimelineDeleter{},
		)
		if _, err := h(signedResult(t, failVerdict()), nil); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !tweetUpdated {
			t.Fatal("the author signed it with an earlier NodeId")
		}
	})

	t.Run("strict majority of signed votes is applied", func(t *testing.T) {
		tweetUpdated := false
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{updateFn: func(domain.Tweet) error {
				tweetUpdated = true
				return nil
			}},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		dissent := map[string]bool{"voter-c": true}
		_, err := h(withDissent(t, failVerdict(), dissent, "voter-a", "voter-b", "voter-c"), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !tweetUpdated {
			t.Fatal("a 2-of-3 FAIL quorum must moderate the tweet")
		}
	})

	t.Run("tweet moderation - missing object id", func(t *testing.T) {
		h := mkHandler(stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{}, stubModerationTimelineDeleter{})
		_, err := h(signedResult(t, event.ModerationVerdictEvent{Type: domain.ModerationTweetType, UserID: owner}), nil)
		if !errors.Is(err, ErrNoObjectID) {
			t.Fatalf("expected ErrNoObjectID, got: %v", err)
		}
	})

	t.Run("tweet moderation - missing user id", func(t *testing.T) {
		h := mkHandler(stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{}, stubModerationTimelineDeleter{})
		_, err := h(signedResult(t, event.ModerationVerdictEvent{Type: domain.ModerationTweetType, ObjectID: &tweetId}), nil)
		if !errors.Is(err, ErrNoUserID) {
			t.Fatalf("expected ErrNoUserID, got: %v", err)
		}
	})

	// Shadow-ban semantics: the offender's node never receives a
	// moderation stream, so the handler must never trigger a
	// user-facing notification — not on OK, not on FAIL, not when the
	// verdict happens to mention the local owner. The notification
	// branch used to fire when `ev.UserID == owner.UserId`; that branch
	// is gone.
	t.Run("tweet moderation FAIL for local owner - still no notification (shadow ban)", func(t *testing.T) {
		notified := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		reason := "inappropriate content"
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:     domain.ModerationTweetType,
			ObjectID: &tweetId,
			UserID:   owner,
			Verdict:  domain.FAIL,
			Reason:   &reason,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if notified {
			t.Fatal("offender must NOT be notified (shadow-ban semantics)")
		}
	})

	// ReporterID set + matching the local owner turns the same handler into a notifying one.
	t.Run("reported tweet actioned - notifies the reporter", func(t *testing.T) {
		var got domain.Notification
		notified := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				got = not
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		reason := "Hate"
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.FAIL,
			Reason:     &reason,
			ReporterID: owner, // delivered straight to the reporter
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if !notified {
			t.Fatal("the reporter must be notified")
		}
		if got.RecepientId != owner {
			t.Fatalf("notification must target the reporter, got %q", got.RecepientId)
		}
		if got.Type != domain.NotificationModerationType {
			t.Fatalf("expected moderation notification, got %q", got.Type)
		}
		if !strings.Contains(got.Text, "tweet") || !strings.Contains(got.Text, "Hate") {
			t.Fatalf("unexpected notification text: %q", got.Text)
		}
	})

	t.Run("chair and takeover verdicts notify the reporter once", func(t *testing.T) {
		notifications := 0
		h := mkHandler(
			stubModerationNotifier{addFn: func(domain.Notification) error {
				notifications++
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		verdict := event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.OK,
			ReporterID: owner,
		}
		otherTweet := "tweet-2"
		otherVerdict := verdict
		otherVerdict.ObjectID = &otherTweet
		for _, buf := range [][]byte{
			withVotes(t, verdict, "voter-1", "voter-2", "voter-3"),
			withVotes(t, verdict, "voter-2", "voter-1", "voter-3"),
			withVotes(t, otherVerdict, "voter-1", "voter-2", "voter-3"),
		} {
			if _, err := h(buf, nil); err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		}
		if notifications != 2 {
			t.Fatalf("expected one notification per reported tweet, got %d", notifications)
		}
	})

	t.Run("verdict naming another reporter is not notified locally", func(t *testing.T) {
		notified := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.FAIL,
			ReporterID: "someone-else",
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if notified {
			t.Fatal("must not notify when the verdict names a different reporter")
		}
	})

	t.Run("tweet moderation FAIL for other user - no notification", func(t *testing.T) {
		notified := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:     domain.ModerationTweetType,
			ObjectID: &tweetId,
			UserID:   "other-user",
			Verdict:  domain.FAIL,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if notified {
			t.Fatal("should not notify for other user")
		}
	})

	t.Run("unknown moderation type - returns accepted", func(t *testing.T) {
		h := mkHandler(stubModerationNotifier{}, stubModerationTweetUpdater{}, stubModerationUserUpdater{}, stubModerationTimelineDeleter{})
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:   domain.ModerationObjectType(99),
			UserID: owner,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted for unknown type, got: %v", resp)
		}
	})

	t.Run("tweet moderation - updates tweet and keeps it in the timeline hidden", func(t *testing.T) {
		tweetUpdated := false
		hiddenInTimeline := ""
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{updateFn: func(tweet domain.Tweet) error {
				tweetUpdated = true
				if tweet.Moderation == nil {
					t.Fatal("expected moderation info")
				}
				return nil
			}},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{
				deleteFn: func(_, _ string) error {
					t.Fatal("a tweet the owner may open stays in the timeline")
					return nil
				},
				setFn: func(userId, id string, moderation domain.TweetModeration) error {
					hiddenInTimeline = userId + "/" + id + ":" + *moderation.Reason
					return nil
				},
			},
		)
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:     domain.ModerationTweetType,
			ObjectID: &tweetId,
			UserID:   "offender",
			Verdict:  domain.FAIL,
			Reason:   &hate,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if !tweetUpdated {
			t.Fatal("expected tweet to be updated")
		}
		if hiddenInTimeline != owner+"/"+tweetId+":"+hate {
			t.Fatalf("the row of the local owner's timeline must be hidden, got %q", hiddenInTimeline)
		}
	})

	t.Run("tweet moderation FAIL - blocklists the tweet", func(t *testing.T) {
		var blocklisted string
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{
				updateFn: func(domain.Tweet) error { return database.ErrTweetNotFound },
				blocklistFn: func(id string) error {
					blocklisted = id
					return nil
				},
			},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		_, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:     domain.ModerationTweetType,
			ObjectID: &tweetId,
			UserID:   "offender",
			Verdict:  domain.FAIL,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if blocklisted != tweetId {
			t.Fatalf("an uncached moderated tweet must still be blocklisted, got %q", blocklisted)
		}
	})

	t.Run("tweet moderation FAIL - a copy that must never be opened is not kept", func(t *testing.T) {
		csam := "Hate, Child Exploitation"
		for name, reason := range map[string]*string{
			"child exploitation": &csam,
			"no class named":     nil,
		} {
			t.Run(name, func(t *testing.T) {
				var deleted string
				h := mkHandler(
					stubModerationNotifier{},
					stubModerationTweetUpdater{
						updateFn: func(domain.Tweet) error {
							t.Fatal("the copy must not be kept with the verdict")
							return nil
						},
						deleteFn: func(userID, id string) error {
							deleted = userID + "/" + id
							return nil
						},
					},
					stubModerationUserUpdater{},
					stubModerationTimelineDeleter{},
				)
				_, err := h(signedResult(t, event.ModerationVerdictEvent{
					Type:     domain.ModerationTweetType,
					ObjectID: &tweetId,
					UserID:   "offender",
					Verdict:  domain.FAIL,
					Reason:   reason,
				}), nil)
				if err != nil {
					t.Fatalf("unexpected err: %v", err)
				}
				if deleted != "offender/"+tweetId {
					t.Fatalf("expected the cached copy to be deleted, got %q", deleted)
				}
			})
		}
	})

	t.Run("tweet moderation FAIL - deletes from the local owner's timeline", func(t *testing.T) {
		var gotUserID, gotTweetID string
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{deleteFn: func(userID, tweetID string) error {
				gotUserID, gotTweetID = userID, tweetID
				return nil
			}},
		)
		_, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:     domain.ModerationTweetType,
			ObjectID: &tweetId,
			UserID:   "offender",
			Verdict:  domain.FAIL,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if gotUserID != owner {
			t.Fatalf("timeline delete must use the local owner's id, got %q", gotUserID)
		}
		if gotTweetID != tweetId {
			t.Fatalf("expected tweet %q deleted, got %q", tweetId, gotTweetID)
		}
	})

	t.Run("unreviewable report - notifies reporter honestly", func(t *testing.T) {
		var got domain.Notification
		notified := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				got = not
				return nil
			}},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{},
		)
		reason := event.ModerationReasonUnavailable
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.OK,
			Reason:     &reason,
			ReporterID: owner,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if !notified {
			t.Fatal("the reporter must be notified")
		}
		if !strings.Contains(got.Text, "could not be reviewed") {
			t.Fatalf("expected 'could not be reviewed' wording, got: %q", got.Text)
		}
		if strings.Contains(got.Text, "no violation") {
			t.Fatalf("a fetch failure must not read as a clean verdict: %q", got.Text)
		}
	})

	// An OK verdict arrives only on the reporter-bound delivery. It must
	// notify the reporter with the "no violation" wording and leave the
	// local tweet and timeline untouched.
	t.Run("reported tweet cleared - notifies reporter, no isolation", func(t *testing.T) {
		var got domain.Notification
		notified := false
		tweetUpdated := false
		timelineDeleted := false
		h := mkHandler(
			stubModerationNotifier{addFn: func(not domain.Notification) error {
				notified = true
				got = not
				return nil
			}},
			stubModerationTweetUpdater{updateFn: func(tweet domain.Tweet) error {
				tweetUpdated = true
				return nil
			}},
			stubModerationUserUpdater{},
			stubModerationTimelineDeleter{deleteFn: func(userID, tweetID string) error {
				timelineDeleted = true
				return nil
			}},
		)
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:       domain.ModerationTweetType,
			ObjectID:   &tweetId,
			UserID:     "offender",
			Verdict:    domain.OK,
			ReporterID: owner,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if !notified {
			t.Fatal("the reporter must be notified about the OK verdict")
		}
		if !strings.Contains(got.Text, "no violation") {
			t.Fatalf("expected 'no violation' wording, got: %q", got.Text)
		}
		if tweetUpdated {
			t.Fatal("an OK verdict must not update the local tweet")
		}
		if timelineDeleted {
			t.Fatal("an OK verdict must not delete anything from the timeline")
		}
	})

	// New: profile-level moderation marks the user row and never errors
	// out when the user isn't cached locally (observer doesn't follow).
	t.Run("user moderation - sets user.Moderation flag", func(t *testing.T) {
		var updated domain.User
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{
				getFn: func(userId string) (domain.User, error) {
					user := newModeratedAuthor(userId)
					user.Bio = "old bio"
					return user, nil
				},
				updateFn: func(userId string, user domain.User) (domain.User, error) {
					updated = user
					return user, nil
				},
			},
			stubModerationTimelineDeleter{},
		)
		reason := "abuse"
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:    domain.ModerationUserType,
			UserID:  target,
			Verdict: domain.FAIL,
			Reason:  &reason,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if updated.Moderation == nil || !updated.Moderation.IsModerated {
			t.Fatalf("expected user moderation flag set: %+v", updated.Moderation)
		}
		if updated.Bio != "old bio" {
			t.Fatalf("Bio must not be wiped — UI hides it on the flag, not the storage: got %q", updated.Bio)
		}
	})

	t.Run("user moderation - unknown user is a no-op", func(t *testing.T) {
		updateCalled := false
		h := mkHandler(
			stubModerationNotifier{},
			stubModerationTweetUpdater{},
			stubModerationUserUpdater{
				getFn: func(userId string) (domain.User, error) {
					return domain.User{}, database.ErrUserNotFound
				},
				updateFn: func(userId string, user domain.User) (domain.User, error) {
					updateCalled = true
					return user, nil
				},
			},
			stubModerationTimelineDeleter{},
		)
		resp, err := h(signedResult(t, event.ModerationVerdictEvent{
			Type:    domain.ModerationUserType,
			UserID:  target,
			Verdict: domain.FAIL,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if updateCalled {
			t.Fatal("update must not be called when the user isn't cached")
		}
	})
}
