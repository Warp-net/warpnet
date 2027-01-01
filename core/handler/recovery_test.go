//nolint:all
package handler

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/event"
)

type stubRecoveryPhraseRepo struct {
	isOldNodeId    bool
	nodePrivateKey ed25519.PrivateKey
	phrase         string
	login          string
	password       string
	err            error
}

func (s *stubRecoveryPhraseRepo) GetRecoveryPhrase(login, password string) (string, error) {
	s.login, s.password = login, password
	return s.phrase, s.err
}

func (s *stubRecoveryPhraseRepo) ListNodePrivateKeys() []ed25519.PrivateKey {
	if s.nodePrivateKey == nil {
		return []ed25519.PrivateKey{testSignerKey}
	}
	return []ed25519.PrivateKey{s.nodePrivateKey}
}

func (s *stubRecoveryPhraseRepo) IsSimpleNodeId(string, string) (bool, error) {
	return s.isOldNodeId, nil
}

func (s *stubRecoveryPhraseRepo) DeriveNodePrivateKey() (ed25519.PrivateKey, error) {
	return testSignerKey, nil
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

	t.Run("keeps the login as typed: spaces are part of the secret", func(t *testing.T) {
		repo := &stubRecoveryPhraseRepo{phrase: "words"}
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: " alice ", Password: "Password1!"})
		if _, err := StreamGetRecoveryPhraseHandler(repo)(buf, nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if repo.login != " alice " {
			t.Fatalf("the login was changed to %q", repo.login)
		}
	})

	t.Run("a password of blanks is empty", func(t *testing.T) {
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: "alice", Password: " \t\r\n "})
		repo := &stubRecoveryPhraseRepo{}
		if _, err := StreamGetRecoveryPhraseHandler(repo)(buf, nil); err == nil {
			t.Fatal("expected an error")
		}
		if repo.login != "" {
			t.Fatal("the repo must not be asked")
		}
	})

	t.Run("odd payloads are refused without asking the repo", func(t *testing.T) {
		for _, payload := range []string{"null", "{}", `{"login":123,"password":"x"}`, `{"login":["a"]}`, `[]`, `"text"`} {
			repo := &stubRecoveryPhraseRepo{}
			if _, err := StreamGetRecoveryPhraseHandler(repo)([]byte(payload), nil); err == nil {
				t.Fatalf("%s: expected an error", payload)
			}
			if repo.login != "" || repo.password != "" {
				t.Fatalf("%s: the repo was asked", payload)
			}
		}
	})

	t.Run("extra fields and huge values reach the repo untouched", func(t *testing.T) {
		repo := &stubRecoveryPhraseRepo{phrase: "words"}
		login := strings.Repeat("л", 1<<16)
		buf := []byte(`{"login":"` + login + `","password":"Password1!","phrase":"injected","is_admin":true}`)
		resp, err := StreamGetRecoveryPhraseHandler(repo)(buf, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if repo.login != login {
			t.Fatal("the long login was cut")
		}
		if got := resp.(event.RecoveryPhraseResponse); got.Phrase != "words" {
			t.Fatalf("the payload changed the answer: %#v", got)
		}
	})

	t.Run("tells when the phrase works only on this device", func(t *testing.T) {
		buf := marshal(t, event.GetRecoveryPhraseEvent{Login: "alice", Password: "Password1!"})
		older, _ := newRestoreKey(t)
		for want, key := range map[bool]ed25519.PrivateKey{false: testSignerKey, true: older} {
			resp, err := StreamGetRecoveryPhraseHandler(&stubRecoveryPhraseRepo{phrase: "words", nodePrivateKey: key})(buf, nil)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.(event.RecoveryPhraseResponse).IsSimpleNodeId {
				t.Fatal("the repo says the NodeId is a new one")
			}
			if got := resp.(event.RecoveryPhraseResponse).IsOnlyForThisDevice; got != want {
				t.Fatalf("expected %v, got %v", want, got)
			}
		}
	})
}
