//nolint:all
package handler

import (
	"errors"
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type stubReportPublisher struct {
	publishFn func(ev event.ReportEvent) error
}

func (s stubReportPublisher) PublishReport(ev event.ReportEvent) error {
	if s.publishFn != nil {
		return s.publishFn(ev)
	}
	return nil
}

type stubReportTweetStorer struct{ tweet domain.Tweet }

func (s stubReportTweetStorer) Get(userId, tweetId string) (domain.Tweet, error) {
	if s.tweet.Id != tweetId || s.tweet.UserId != userId {
		return domain.Tweet{}, database.ErrTweetNotFound
	}
	return s.tweet, nil
}

type stubReportUserStorer struct{ user domain.User }

func (s stubReportUserStorer) Get(userId string) (domain.User, error) {
	if s.user.Id != userId {
		return domain.User{}, database.ErrUserNotFound
	}
	return s.user, nil
}

func TestStreamReportHandler_SendsTheSignedCopy(t *testing.T) {
	nodeId, ownStream := nodeIdentity(t)
	owner := stubAuth{owner: domain.Owner{NodeId: nodeId.String()}}
	tweetId := "tweet-1"
	signedTweet := &domain.SignedRecord{Body: "tweet"}
	signedProfile := &domain.SignedRecord{Body: "profile"}

	var published event.ReportEvent
	h := StreamReportHandler(
		stubReportPublisher{publishFn: func(ev event.ReportEvent) error {
			published = ev
			return nil
		}},
		owner,
		stubReportTweetStorer{domain.Tweet{Id: tweetId, UserId: "user", SignedRecord: signedTweet}},
		stubReportUserStorer{domain.User{Id: "user", SignedRecord: signedProfile}},
	)

	for name, tc := range map[string]struct {
		report event.ReportEvent
		want   *domain.SignedRecord
	}{
		"tweet":   {event.ReportEvent{Type: domain.ModerationTweetType, TargetUserID: "user", ObjectID: &tweetId}, signedTweet},
		"profile": {event.ReportEvent{Type: domain.ModerationUserType, TargetUserID: "user"}, signedProfile},
		"no copy": {event.ReportEvent{Type: domain.ModerationUserType, TargetUserID: "stranger"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tc.report.TargetNodeID, tc.report.Reason = "node", "spam"
			if _, err := h(marshal(t, tc.report), ownStream); err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if published.SignedRecord != tc.want {
				t.Fatalf("published %+v, want %+v", published.SignedRecord, tc.want)
			}
		})
	}
}

func TestStreamReportHandler(t *testing.T) {
	tweetID := "tweet-1"

	nodeId, ownStream := nodeIdentity(t)
	owner := stubAuth{owner: domain.Owner{NodeId: nodeId.String()}}

	mkHandler := func(pub stubReportPublisher) func([]byte, interface{}) (any, error) {
		h := StreamReportHandler(pub, owner, stubReportTweetStorer{}, stubReportUserStorer{})
		return func(buf []byte, _ interface{}) (any, error) { return h(buf, ownStream) }
	}

	t.Run("invalid json", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("missing target_user_id", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetNodeID: "node",
			Reason:       "spam",
			Type:         domain.ModerationUserType,
		}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("missing target_node_id", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			Reason:       "spam",
			Type:         domain.ModerationUserType,
		}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("empty reason", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "",
			Type:         domain.ModerationUserType,
		}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("whitespace-only reason rejected", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "   \t\n  ",
			Type:         domain.ModerationUserType,
		}), nil)
		if err == nil {
			t.Fatal("expected error: whitespace-only reason should not pass")
		}
	})

	t.Run("oversized reason rejected", func(t *testing.T) {
		long := make([]byte, MaxReportReasonLen+1)
		for i := range long {
			long[i] = 'a'
		}
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       string(long),
			Type:         domain.ModerationUserType,
		}), nil)
		if err == nil {
			t.Fatal("expected error: oversized reason should be rejected")
		}
	})

	// The limit counts runes: a non-ASCII reason is several bytes per
	// character, and a byte-counted limit would reject it far short of 256.
	t.Run("non-ascii reason within the rune limit accepted", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       strings.Repeat("я", MaxReportReasonLen),
			Type:         domain.ModerationUserType,
		}), nil)
		if err != nil {
			t.Fatalf("non-ascii reason within the limit was rejected: %v", err)
		}
	})

	t.Run("non-ascii reason past the rune limit rejected", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       strings.Repeat("я", MaxReportReasonLen+1),
			Type:         domain.ModerationUserType,
		}), nil)
		if !errors.Is(err, ErrReportReasonLong) {
			t.Fatalf("expected ErrReportReasonLong, got: %v", err)
		}
	})

	// The node stamps its own owner on a report when it publishes it, so a
	// report reaching it from anywhere but its own client is somebody else
	// filing under this node's name.
	t.Run("report from another node is refused", func(t *testing.T) {
		strangerId, strangerStream := nodeIdentity(t)
		if strangerId.String() == nodeId.String() {
			t.Fatal("the stranger must be another node")
		}
		published := false
		h := StreamReportHandler(stubReportPublisher{publishFn: func(event.ReportEvent) error {
			published = true
			return nil
		}}, owner, stubReportTweetStorer{}, stubReportUserStorer{})
		_, err := h(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "spam",
			Type:         domain.ModerationUserType,
		}), strangerStream)
		if !errors.Is(err, warpnet.ErrForeignAuthor) {
			t.Fatalf("expected ErrForeignAuthor, got: %v", err)
		}
		if published {
			t.Fatal("a report this node did not file must never reach the moderators")
		}
	})

	t.Run("reply type rejected", func(t *testing.T) {
		objID := domain.ID("some-id")
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "spam",
			Type:         domain.ModerationReplyType,
			ObjectID:     &objID,
		}), nil)
		if err == nil {
			t.Fatal("expected error: reply reports must be rejected end-to-end")
		}
	})

	t.Run("tweet report requires object_id", func(t *testing.T) {
		_, err := mkHandler(stubReportPublisher{})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "abuse",
			Type:         domain.ModerationTweetType,
		}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	// Reason is now a free-form string — the moderator engine decides
	// what to weight, the handler just forwards.
	t.Run("free-form reason is accepted", func(t *testing.T) {
		var got event.ReportEvent
		resp, err := mkHandler(stubReportPublisher{publishFn: func(ev event.ReportEvent) error {
			got = ev
			return nil
		}})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "something the reporter typed",
			Type:         domain.ModerationUserType,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if got.Reason != "something the reporter typed" {
			t.Fatalf("publisher received wrong reason: %+v", got)
		}
	})

	t.Run("tweet report happy path", func(t *testing.T) {
		published := false
		resp, err := mkHandler(stubReportPublisher{publishFn: func(ev event.ReportEvent) error {
			published = true
			return nil
		}})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "illegal",
			Type:         domain.ModerationTweetType,
			ObjectID:     &tweetID,
		}), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("expected accepted, got: %v", resp)
		}
		if !published {
			t.Fatal("expected publisher to be called")
		}
	})

	t.Run("publisher error is surfaced", func(t *testing.T) {
		boom := errors.New("publish boom")
		_, err := mkHandler(stubReportPublisher{publishFn: func(ev event.ReportEvent) error {
			return boom
		}})(marshal(t, event.ReportEvent{
			TargetUserID: "user",
			TargetNodeID: "node",
			Reason:       "spam",
			Type:         domain.ModerationUserType,
		}), nil)
		if !errors.Is(err, boom) {
			t.Fatalf("expected boom, got: %v", err)
		}
	})
}
