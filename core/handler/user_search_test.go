//nolint:all
package handler

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type stubSearchUserFetcher struct {
	searchFn func(query string, limit *uint64, cursor *string) ([]domain.User, string, error)
}

// Satisfy UserFetcher; only Search is used by the search handler.
func (s stubSearchUserFetcher) Create(u domain.User) (domain.User, error) { return u, nil }
func (s stubSearchUserFetcher) Get(id string) (domain.User, error)        { return domain.User{Id: id}, nil }
func (s stubSearchUserFetcher) List(_ *uint64, _ *string) ([]domain.User, string, error) {
	return nil, "end", nil
}
func (s stubSearchUserFetcher) Search(q string, l *uint64, c *string) ([]domain.User, string, error) {
	if s.searchFn != nil {
		return s.searchFn(q, l, c)
	}
	return nil, "end", nil
}
func (s stubSearchUserFetcher) WhoToFollow(_ string, _ *uint64, _ *string) ([]domain.User, string, error) {
	return nil, "end", nil
}
func (s stubSearchUserFetcher) Update(_ string, u domain.User) (domain.User, error) { return u, nil }
func (s stubSearchUserFetcher) CreateWithTTL(u domain.User, _ time.Duration) (domain.User, error) {
	return u, nil
}

func TestStreamSearchUsersHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		_, err := StreamSearchUsersHandler(stubSearchUserFetcher{}, ratelimit.NewSemaphore(1))([]byte("{"), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("empty query", func(t *testing.T) {
		_, err := StreamSearchUsersHandler(stubSearchUserFetcher{}, ratelimit.NewSemaphore(1))(marshal(t, event.SearchUsersEvent{}), nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("repo error", func(t *testing.T) {
		repoErr := errors.New("boom")
		_, err := StreamSearchUsersHandler(stubSearchUserFetcher{searchFn: func(_ string, _ *uint64, _ *string) ([]domain.User, string, error) {
			return nil, "", repoErr
		}}, ratelimit.NewSemaphore(1))(marshal(t, event.SearchUsersEvent{Query: "alice"}), nil)
		if !errors.Is(err, repoErr) {
			t.Fatalf("expected repo error: %v", err)
		}
	})
	t.Run("filters out Warpnet users federated back by a gateway", func(t *testing.T) {
		resp, err := StreamSearchUsersHandler(stubSearchUserFetcher{searchFn: func(_ string, _ *uint64, _ *string) ([]domain.User, string, error) {
			return []domain.User{
				{Id: "01KTRA1QJ8M2W7Y4ZB6C9D3E5F@warpnet-gw.example", Username: "alice testnet"},
				{Id: "alice@mastodon.social", Username: "alice"},
			}, "end", nil
		}}, ratelimit.NewSemaphore(1))(marshal(t, event.SearchUsersEvent{Query: "alice"}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		r := resp.(event.SearchUsersResponse)
		if len(r.Users) != 1 || r.Users[0].Id != "alice@mastodon.social" {
			t.Fatalf("expected only alice@mastodon.social, got: %+v", r.Users)
		}
	})
	t.Run("too many searches at once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			limiter := ratelimit.NewSemaphore(1)
			if err := limiter.Acquire(t.Context()); err != nil {
				t.Fatal(err)
			}
			searched := false
			_, err := StreamSearchUsersHandler(stubSearchUserFetcher{searchFn: func(_ string, _ *uint64, _ *string) ([]domain.User, string, error) {
				searched = true
				return nil, "end", nil
			}}, limiter)(marshal(t, event.SearchUsersEvent{Query: "alice"}), nil)
			if !errors.Is(err, errTooManySearches) || searched {
				t.Fatalf("a search that waits past its slot must be refused unread: %v", err)
			}
			limiter.Release()
			if _, err := StreamSearchUsersHandler(stubSearchUserFetcher{}, limiter)(marshal(t, event.SearchUsersEvent{Query: "alice"}), nil); err != nil {
				t.Fatalf("a free slot lets the search run: %v", err)
			}
		})
	})
	t.Run("happy path passes through cursor and limit", func(t *testing.T) {
		var gotQuery string
		var gotLimit *uint64
		var gotCursor *string
		limit := uint64(5)
		cursor := "abc"
		resp, err := StreamSearchUsersHandler(stubSearchUserFetcher{searchFn: func(q string, l *uint64, c *string) ([]domain.User, string, error) {
			gotQuery = q
			gotLimit = l
			gotCursor = c
			return []domain.User{{Id: "u1", Username: "alice"}}, "end", nil
		}}, ratelimit.NewSemaphore(1))(marshal(t, event.SearchUsersEvent{Query: "alice", Limit: &limit, Cursor: &cursor}), nil)
		if err != nil {
			t.Fatalf("unexpected: %v", err)
		}
		r := resp.(event.SearchUsersResponse)
		if len(r.Users) != 1 || r.Users[0].Username != "alice" {
			t.Fatalf("bad users: %+v", r.Users)
		}
		if r.Cursor != "end" {
			t.Fatalf("bad cursor: %s", r.Cursor)
		}
		if gotQuery != "alice" {
			t.Fatalf("bad query: %s", gotQuery)
		}
		if gotLimit == nil || *gotLimit != 5 {
			t.Fatalf("bad limit: %v", gotLimit)
		}
		if gotCursor == nil || *gotCursor != "abc" {
			t.Fatalf("bad cursor: %v", gotCursor)
		}
	})
}

func (stubSearchUserFetcher) UpdateNodeId(_, _ string, user domain.User) (domain.User, error) {
	return user, nil
}
