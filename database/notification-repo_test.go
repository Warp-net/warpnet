//nolint:all
package database

import (
	"testing"
	"time"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/google/uuid"
	"github.com/stretchr/testify/suite"
)

type NotificationsRepoTestSuite struct {
	suite.Suite

	db   *local_store.DB
	repo *NotificationsRepo
}

func (s *NotificationsRepoTestSuite) SetupSuite() {
	s.db = newTestDB(s.T())
	s.repo = NewNotificationsRepo(s.db)
}

func (s *NotificationsRepoTestSuite) TestAddAndListNotifications() {
	userId := uuid.New().String()

	not1 := domain.Notification{
		Type:        domain.NotificationReactionType,
		Text:        "someone reacted your tweet",
		RecepientId: userId,
		IsRead:      false,
		CreatedAt:   time.Now().Add(-2 * time.Second),
	}
	not2 := domain.Notification{
		Type:        domain.NotificationReplyType,
		Text:        "someone replied to your tweet",
		RecepientId: userId,
		IsRead:      false,
		CreatedAt:   time.Now().Add(-1 * time.Second),
	}
	not3 := domain.Notification{
		Type:        domain.NotificationFollowType,
		Text:        "someone followed you",
		RecepientId: userId,
		IsRead:      true,
		CreatedAt:   time.Now(),
	}

	err := s.repo.Add(not1)
	s.Require().NoError(err)
	err = s.repo.Add(not2)
	s.Require().NoError(err)
	err = s.repo.Add(not3)
	s.Require().NoError(err)

	limit := uint64(10)
	nots, cursor, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots, 3)
	s.Equal("end", cursor)

	// Newest-first ordering (reversed-timestamp keys).
	s.Equal(not3.Text, nots[0].Text)
	s.Equal(not2.Text, nots[1].Text)
	s.Equal(not1.Text, nots[2].Text)
}

func (s *NotificationsRepoTestSuite) TestUnreadCountWalksAllPages() {
	userId := uuid.New().String()

	// Shrink the internal page size so the scan must take multiple
	// iterations: with 7 items at pageSize=3 the loop runs at least
	// three times. Without the multi-page walk, the test would still
	// pass on a "first page only" UnreadCount when the items happen
	// to fit in one page.
	origPageSize := unreadCountPageSize
	unreadCountPageSize = 3
	defer func() { unreadCountPageSize = origPageSize }()

	for i := 0; i < 7; i++ {
		s.Require().NoError(s.repo.Add(domain.Notification{
			Type:        domain.NotificationReactionType,
			Text:        "unread",
			RecepientId: userId,
			IsRead:      false,
		}))
	}
	for i := 0; i < 3; i++ {
		s.Require().NoError(s.repo.Add(domain.Notification{
			Type:        domain.NotificationReplyType,
			Text:        "read",
			RecepientId: userId,
			IsRead:      true,
		}))
	}

	count, _, err := s.repo.UnreadCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(7), count)
}

func (s *NotificationsRepoTestSuite) TestUnreadCountReturnsUnreadMessages() {
	userId := uuid.New().String()

	origPageSize := unreadCountPageSize
	unreadCountPageSize = 2
	defer func() { unreadCountPageSize = origPageSize }()

	now := time.Now()
	add := func(id string, notType domain.NotificationType, isRead bool, age time.Duration) {
		s.Require().NoError(s.repo.Add(domain.Notification{
			Id: id, Type: notType, RecepientId: userId, IsRead: isRead, CreatedAt: now.Add(-age),
		}))
	}
	add("follow", domain.NotificationFollowType, false, time.Second)
	add("reply", domain.NotificationReplyType, false, 2*time.Second)
	add("read-message", domain.NotificationMessageType, true, 3*time.Second)
	add("message", domain.NotificationMessageType, false, 4*time.Second)

	count, messages, err := s.repo.UnreadCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(3), count)
	s.Require().Len(messages, 1)
	s.Equal("message", messages[0].Id)
}

func (s *NotificationsRepoTestSuite) TestUnreadCount_MissingUserId() {
	_, _, err := s.repo.UnreadCount("")
	s.Require().Error(err)
}

func (s *NotificationsRepoTestSuite) TestMarkRead() {
	userId := uuid.New().String()

	s.Require().NoError(s.repo.Add(domain.Notification{
		Type:        domain.NotificationReactionType,
		Text:        "unread",
		RecepientId: userId,
	}))

	nots, _, err := s.repo.List(userId, nil, nil)
	s.Require().NoError(err)
	s.Require().Len(nots, 1)
	s.False(nots[0].IsRead)

	s.Require().NoError(s.repo.MarkRead(userId, nots[0].Id))

	got, err := s.repo.Get(userId, nots[0].Id)
	s.Require().NoError(err)
	s.True(got.IsRead)

	count, _, err := s.repo.UnreadCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)

	// Marking an already-read notification is a no-op, not an error.
	s.Require().NoError(s.repo.MarkRead(userId, nots[0].Id))
}

func (s *NotificationsRepoTestSuite) TestMarkRead_MissingIds() {
	s.Require().Error(s.repo.MarkRead("", "some-id"))
	s.Require().Error(s.repo.MarkRead(uuid.New().String(), ""))
}

func (s *NotificationsRepoTestSuite) TestMarkRead_NotFound() {
	err := s.repo.MarkRead(uuid.New().String(), "missing-id")
	s.Require().ErrorIs(err, ErrNotificationsNotFound)
}

func (s *NotificationsRepoTestSuite) TestMarkAllReadWalksAllPages() {
	userId := uuid.New().String()

	// Shrink the page size so the unread-key scan must paginate; this is
	// the regression the endpoint exists for — "mark all" used to cover
	// only the first page.
	origPageSize := unreadCountPageSize
	unreadCountPageSize = 3
	defer func() { unreadCountPageSize = origPageSize }()

	for i := 0; i < 8; i++ {
		s.Require().NoError(s.repo.Add(domain.Notification{
			Type:        domain.NotificationReactionType,
			Text:        "unread",
			RecepientId: userId,
		}))
	}

	s.Require().NoError(s.repo.MarkAllRead(userId))

	count, _, err := s.repo.UnreadCount(userId)
	s.Require().NoError(err)
	s.Equal(uint64(0), count)

	nots, _, err := s.repo.List(userId, nil, nil)
	s.Require().NoError(err)
	s.Require().Len(nots, 8)
	for _, n := range nots {
		s.True(n.IsRead)
	}
}

func (s *NotificationsRepoTestSuite) TestMarkAllRead_MissingUserId() {
	s.Require().Error(s.repo.MarkAllRead(""))
}

func (s *NotificationsRepoTestSuite) TestMarkAllRead_DoesNotTouchOtherUsers() {
	userA := uuid.New().String()
	userB := uuid.New().String()

	s.Require().NoError(s.repo.Add(domain.Notification{
		Type: domain.NotificationReactionType, Text: "a", RecepientId: userA,
	}))
	s.Require().NoError(s.repo.Add(domain.Notification{
		Type: domain.NotificationReactionType, Text: "b", RecepientId: userB,
	}))

	s.Require().NoError(s.repo.MarkAllRead(userA))

	countA, _, err := s.repo.UnreadCount(userA)
	s.Require().NoError(err)
	s.Equal(uint64(0), countA)

	countB, _, err := s.repo.UnreadCount(userB)
	s.Require().NoError(err)
	s.Equal(uint64(1), countB)
}

func (s *NotificationsRepoTestSuite) TestUnreadCount_EmptyUser() {
	count, _, err := s.repo.UnreadCount(uuid.New().String())
	s.Require().NoError(err)
	s.Equal(uint64(0), count)
}

func (s *NotificationsRepoTestSuite) TestAddNotification_MissingUserId() {
	not := domain.Notification{
		Type: domain.NotificationReactionType,
		Text: "test",
	}
	err := s.repo.Add(not)
	s.Error(err)
	s.Contains(err.Error(), "missing user id")
}

func (s *NotificationsRepoTestSuite) TestListNotifications_MissingUserId() {
	_, _, err := s.repo.List("", nil, nil)
	s.Error(err)
	s.Contains(err.Error(), "missing user id")
}

func (s *NotificationsRepoTestSuite) TestListNotifications_Empty() {
	userId := uuid.New().String()
	limit := uint64(10)
	nots, cursor, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Empty(nots)
	s.Equal("end", cursor)
}

func (s *NotificationsRepoTestSuite) TestAddNotification_AutoGeneratesIdAndTime() {
	userId := uuid.New().String()
	not := domain.Notification{
		Type:        domain.NotificationRetweetType,
		Text:        "retweeted",
		RecepientId: userId,
	}

	err := s.repo.Add(not)
	s.Require().NoError(err)

	limit := uint64(10)
	nots, _, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots, 1)
	s.NotEmpty(nots[0].Id)
	s.False(nots[0].CreatedAt.IsZero())
}

func (s *NotificationsRepoTestSuite) TestAddMultipleNotificationTypes() {
	userId := uuid.New().String()

	types := []domain.NotificationType{
		domain.NotificationReactionType,
		domain.NotificationReplyType,
		domain.NotificationRetweetType,
		domain.NotificationFollowType,
		domain.NotificationMentionType,
		domain.NotificationModerationType,
	}

	for i, notType := range types {
		not := domain.Notification{
			Type:        notType,
			Text:        "notification " + notType.String(),
			RecepientId: userId,
			CreatedAt:   time.Now().Add(-time.Duration(len(types)-i) * time.Second),
		}
		err := s.repo.Add(not)
		s.Require().NoError(err)
	}

	limit := uint64(20)
	nots, _, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots, len(types))
}

func (s *NotificationsRepoTestSuite) TestListNotifications_Pagination() {
	userId := uuid.New().String()

	for i := 0; i < 5; i++ {
		not := domain.Notification{
			Type:        domain.NotificationReactionType,
			Text:        "notification",
			RecepientId: userId,
			CreatedAt:   time.Now().Add(-time.Duration(5-i) * time.Second),
		}
		err := s.repo.Add(not)
		s.Require().NoError(err)
	}

	limit := uint64(3)
	nots, cursor, err := s.repo.List(userId, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots, 3)
	s.NotEqual("end", cursor)

	nots2, cursor2, err := s.repo.List(userId, &limit, &cursor)
	s.Require().NoError(err)
	s.Len(nots2, 2)
	s.Equal("end", cursor2)
}

func (s *NotificationsRepoTestSuite) TestGetNotification() {
	userId := uuid.New().String()
	not := domain.Notification{
		Id:          uuid.New().String(),
		Type:        domain.NotificationReactionType,
		Text:        "reacted",
		RecepientId: userId,
		CreatedAt:   time.Now(),
	}
	err := s.repo.Add(not)
	s.Require().NoError(err)

	got, err := s.repo.Get(userId, not.Id)
	s.Require().NoError(err)
	s.Equal(not.Id, got.Id)
	s.Equal(not.Text, got.Text)
}

func (s *NotificationsRepoTestSuite) TestGetNotification_NotFound() {
	userId := uuid.New().String()
	_, err := s.repo.Get(userId, "missing-id")
	s.Error(err)
}

func (s *NotificationsRepoTestSuite) TestGetNotification_MissingUserId() {
	_, err := s.repo.Get("", "some-id")
	s.Error(err)
	s.Contains(err.Error(), "missing user id")
}

func (s *NotificationsRepoTestSuite) TestGetNotification_MissingNotificationId() {
	_, err := s.repo.Get("user-id", "")
	s.Error(err)
	s.Contains(err.Error(), "missing notification id")
}

func (s *NotificationsRepoTestSuite) TestNotificationsIsolatedByUser() {
	userId1 := uuid.New().String()
	userId2 := uuid.New().String()

	err := s.repo.Add(domain.Notification{
		Type:        domain.NotificationReactionType,
		Text:        "for user1",
		RecepientId: userId1,
	})
	s.Require().NoError(err)

	err = s.repo.Add(domain.Notification{
		Type:        domain.NotificationReplyType,
		Text:        "for user2",
		RecepientId: userId2,
	})
	s.Require().NoError(err)

	limit := uint64(10)
	nots1, _, err := s.repo.List(userId1, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots1, 1)
	s.Equal("for user1", nots1[0].Text)

	nots2, _, err := s.repo.List(userId2, &limit, nil)
	s.Require().NoError(err)
	s.Len(nots2, 1)
	s.Equal("for user2", nots2[0].Text)
}

func (s *NotificationsRepoTestSuite) TestReverseList_ReturnsOnlyNewerThanCursor() {
	userId := uuid.New().String()
	base := time.Now()
	for i := 0; i < 3; i++ {
		s.Require().NoError(s.repo.Add(domain.Notification{
			Id:          uuid.New().String(),
			Type:        domain.NotificationReactionType,
			Text:        "n",
			RecepientId: userId,
			CreatedAt:   base.Add(time.Duration(i) * time.Second),
		}))
	}

	first, cursor, err := s.repo.ReverseList(userId, nil, nil)
	s.Require().NoError(err)
	s.Len(first, 3)
	s.Require().NotEmpty(cursor)

	s.Require().NoError(s.repo.Add(domain.Notification{
		Id:          uuid.New().String(),
		Type:        domain.NotificationReplyType,
		Text:        "newer",
		RecepientId: userId,
		CreatedAt:   base.Add(10 * time.Second),
	}))

	newer, _, err := s.repo.ReverseList(userId, &cursor, nil)
	s.Require().NoError(err)
	s.Len(newer, 1)
	s.Equal("newer", newer[0].Text)
}

func (s *NotificationsRepoTestSuite) TestReverseList_MissingUserId() {
	_, _, err := s.repo.ReverseList("", nil, nil)
	s.Error(err)
	s.Contains(err.Error(), "missing user id")
}

func TestNotificationsRepoTestSuite(t *testing.T) {
	suite.Run(t, new(NotificationsRepoTestSuite))
}

func (s *NotificationsRepoTestSuite) TestReverseList_NewerThanCursor() {
	userId := uuid.New().String()

	s.Require().NoError(s.repo.Add(domain.Notification{
		Type:        domain.NotificationReactionType,
		Text:        "first",
		RecepientId: userId,
		CreatedAt:   time.Now().Add(-2 * time.Second),
	}))

	limit := uint64(10)
	nots, cursor, err := s.repo.ReverseList(userId, nil, &limit)
	s.Require().NoError(err)
	s.Require().Len(nots, 1)
	s.NotEmpty(cursor)

	s.Require().NoError(s.repo.Add(domain.Notification{
		Type:        domain.NotificationReplyType,
		Text:        "second",
		RecepientId: userId,
		CreatedAt:   time.Now(),
	}))

	// Only the notification newer than the cursor comes back.
	nots, _, err = s.repo.ReverseList(userId, &cursor, &limit)
	s.Require().NoError(err)
	s.Require().Len(nots, 1)
	s.Equal("second", nots[0].Text)
}
