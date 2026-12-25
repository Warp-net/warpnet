//nolint:all
package handler

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/event"
)

type stubRecoveryPhraseRepo struct {
	phrase   string
	login    string
	password string
	err      error
}

func (s *stubRecoveryPhraseRepo) GetRecoveryPhrase(login, password string) (string, error) {
	s.login, s.password = login, password
	return s.phrase, s.err
}

func TestStreamGetRecoveryPhraseHandler(t *testing.T) {
	t.Run("invalid payload", func(t *testing.T) {
		if _, err := StreamGetRecoveryPhraseHandler(&stubRecoveryPhraseRepo{})([]byte("{"), nil); err == nil {
			t.Fatal("expected an error")
		}
	})

	t.Run("empty password", func(t *testing.T) {
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: "alice", Password: "  "})
		if _, err := StreamGetRecoveryPhraseHandler(&stubRecoveryPhraseRepo{})(buf, nil); err == nil {
			t.Fatal("expected an error")
		}
	})

	t.Run("empty login", func(t *testing.T) {
		buf := marshal(t, event.GetRecoveryPhraseEvent{Password: "Password1!"})
		if _, err := StreamGetRecoveryPhraseHandler(&stubRecoveryPhraseRepo{})(buf, nil); err == nil {
			t.Fatal("expected an error")
		}
	})

	t.Run("returns the phrase for the trimmed password", func(t *testing.T) {
		repo := &stubRecoveryPhraseRepo{phrase: "twenty four words"}
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: "alice", Password: " Password1! "})
		resp, err := StreamGetRecoveryPhraseHandler(repo)(buf, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got, ok := resp.(event.RecoveryPhraseResponse)
		if !ok || got.Phrase != "twenty four words" {
			t.Fatalf("unexpected response: %#v", resp)
		}
		if repo.login != "alice" || repo.password != "Password1!" {
			t.Fatalf("unexpected credentials: %q %q", repo.login, repo.password)
		}
	})

	t.Run("propagates a wrong password", func(t *testing.T) {
		want := errors.New("wrong password")
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: "alice", Password: "Password1!"})
		if _, err := StreamGetRecoveryPhraseHandler(&stubRecoveryPhraseRepo{err: want})(buf, nil); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	})
}
