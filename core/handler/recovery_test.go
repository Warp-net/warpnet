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
	isSet  bool
	err    error
}

func (s stubRecoveryPhraseRepo) NewRecoveryPhrase() (string, ed25519.PublicKey, error) {
	return s.phrase, nil, s.err
}

func (s stubRecoveryPhraseRepo) DeleteRecoveryPhrase() error { return s.err }

func (s stubRecoveryPhraseRepo) IsRecoveryPhraseSet() (bool, error) { return s.isSet, s.err }

func TestStreamGetRecoverySettingsHandler(t *testing.T) {
	t.Run("reports whether a phrase is set", func(t *testing.T) {
		resp, err := StreamGetRecoverySettingsHandler(stubRecoveryPhraseRepo{isSet: true})(nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got, ok := resp.(event.GetRecoverySettingsResponse)
		if !ok || !got.IsEnabled {
			t.Fatalf("unexpected response: %#v", resp)
		}
	})

	t.Run("propagates a store failure", func(t *testing.T) {
		want := errors.New("bad key wrap")
		if _, err := StreamGetRecoverySettingsHandler(stubRecoveryPhraseRepo{err: want})(nil, nil); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	})
}

func TestStreamDeleteRecoveryPhraseHandler(t *testing.T) {
	t.Run("accepts the deletion", func(t *testing.T) {
		resp, err := StreamDeleteRecoveryPhraseHandler(stubRecoveryPhraseRepo{})(nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp != event.Accepted {
			t.Fatalf("unexpected response: %#v", resp)
		}
	})

	t.Run("propagates a store failure", func(t *testing.T) {
		want := errors.New("disk full")
		if _, err := StreamDeleteRecoveryPhraseHandler(stubRecoveryPhraseRepo{err: want})(nil, nil); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	})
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
