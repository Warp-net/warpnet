//nolint:all
package handler

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/event"
)

type stubRecoveryPhraseRepo struct {
	phrase string
	err    error
}

func (s stubRecoveryPhraseRepo) NewRecoveryPhrase() (string, ed25519.PublicKey, error) {
	return s.phrase, nil, s.err
}

func TestStreamNewRecoveryPhraseHandler(t *testing.T) {
	t.Run("returns the new phrase", func(t *testing.T) {
		resp, err := StreamNewRecoveryPhraseHandler(stubRecoveryPhraseRepo{phrase: "twelve words"})(nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got, ok := resp.(event.RecoveryPhraseResponse)
		if !ok || got.Phrase != "twelve words" {
			t.Fatalf("unexpected response: %#v", resp)
		}
	})

	t.Run("propagates a store failure", func(t *testing.T) {
		want := errors.New("disk full")
		if _, err := StreamNewRecoveryPhraseHandler(stubRecoveryPhraseRepo{err: want})(nil, nil); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	})
}
