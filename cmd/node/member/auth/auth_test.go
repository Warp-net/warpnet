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

WarpNet is provided “as is” without warranty of any kind, either expressed or implied.
Use at your own risk. The maintainers shall not be liable for any damages or data loss
resulting from the use or misuse of this software.
*/

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

//nolint:all
package auth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testNodeID = "12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j"

type fakeAuthRepo struct {
	isSignUp bool
	mu       sync.Mutex

	authErr   error
	authCalls []string

	owner    domain.Owner
	setErr   error
	setOwner []domain.Owner

	token       string
	privKey     ed25519.PrivateKey
	logoutSeen  int
	phraseCalls int
}

func newFakeAuthRepo() *fakeAuthRepo {
	return &fakeAuthRepo{token: "session-token"}
}

func (f *fakeAuthRepo) Authenticate(username, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authCalls = append(f.authCalls, username+":"+password)
	return f.authErr
}

func (f *fakeAuthRepo) RestoreAccess(phrase, username, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authCalls = append(f.authCalls, "phrase->"+username+":"+password)
	return f.authErr
}

func (f *fakeAuthRepo) ChangePassword(username, password, newUsername, newPassword string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authCalls = append(f.authCalls, username+":"+password+"->"+newUsername+":"+newPassword)
	return f.authErr
}

func (f *fakeAuthRepo) GetNodeIdChanges() ([]domain.NodeIdChange, error)             { return nil, nil }
func (f *fakeAuthRepo) SetNodeIdChanges([]domain.NodeIdChange) error                 { return nil }
func (f *fakeAuthRepo) ListOldDerivedNodePrivateKeys() ([]ed25519.PrivateKey, error) { return nil, nil }
func (f *fakeAuthRepo) IsOldNodeId(string, string) (bool, error)                     { return false, nil }
func (f *fakeAuthRepo) IsSignUp() bool                                               { return f.isSignUp }

func (f *fakeAuthRepo) GetNodeIdChangeKey() (ed25519.PrivateKey, error) {
	return ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)), nil
}
func (f *fakeAuthRepo) GetFirstNodePrivateKey() ed25519.PrivateKey        { return f.privKey }
func (f *fakeAuthRepo) DeriveNodePrivateKey() (ed25519.PrivateKey, error) { return f.privKey, nil }
func (f *fakeAuthRepo) SetNodePrivateKey(ed25519.PrivateKey) error        { return nil }
func (f *fakeAuthRepo) ListNodePrivateKeys() []ed25519.PrivateKey {
	return []ed25519.PrivateKey{f.privKey}
}

func (f *fakeAuthRepo) GetRecoveryPhrase(username, password string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.phraseCalls++
	return "recovery phrase for " + username + ":" + password, nil
}

func (f *fakeAuthRepo) SessionToken() string { return f.token }

func (f *fakeAuthRepo) GetOwner() domain.Owner {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owner
}

func (f *fakeAuthRepo) SetOwner(o domain.Owner) (domain.Owner, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setOwner = append(f.setOwner, o)
	if f.setErr != nil {
		return domain.Owner{}, f.setErr
	}
	f.owner = o
	return o, nil
}

func (f *fakeAuthRepo) PrivateKey() ed25519.PrivateKey { return f.privKey }

func (f *fakeAuthRepo) Logout() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logoutSeen++
}

type fakeUserRepo struct {
	mu sync.Mutex

	createErr error
	created   []domain.User
	updated   []domain.User
	updateErr error
}

func (f *fakeUserRepo) Create(user domain.User) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, user)
	if f.createErr != nil {
		return domain.User{}, f.createErr
	}
	return user, nil
}

func (f *fakeUserRepo) Update(userId string, newUser domain.User) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updated = append(f.updated, newUser)
	return newUser, f.updateErr
}

func (f *fakeUserRepo) Get(userId string) (domain.User, error) { return domain.User{Id: userId}, nil }

func (f *fakeUserRepo) UpdateNodeId(_, _ string, user domain.User) (domain.User, error) {
	return user, nil
}

func (f *fakeUserRepo) snapshot() ([]domain.User, []domain.User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.User(nil), f.created...), append([]domain.User(nil), f.updated...)
}

func newService(t *testing.T, authRepo *fakeAuthRepo, userRepo *fakeUserRepo, reply *domain.AuthNodeInfo) *AuthService {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ready := make(chan domain.AuthNodeInfo)
	as := NewAuthService(ctx, authRepo, userRepo, ready)

	if reply != nil {
		go func() {
			select {
			case <-ctx.Done():
				return
			case <-ready: // the request the service publishes
			}
			select {
			case <-ctx.Done():
			case ready <- *reply:
			}
		}()
	}
	return as
}

func TestValidatePassword_RejectsWeakSecrets(t *testing.T) {
	cases := []struct {
		pw   string
		want error
	}{
		{"", errEmptyPassword},
		{"Ab1!", errMinPasswordLength},
		{"Abcdefg1", errPasswordSpecialRequired},
		{"abcdefg1!", errPasswordUpperCaseRequired},
		{"ABCDEFG1!", errPasswordLowerCaseRequired},
		{"Abcdefgh!", errPasswordDigitRequired},
		{strings.Repeat("Aa1!", 9), errMaxPasswordLength},
		{"ПАРОЛЬ1A!", errPasswordLowerCaseRequired},
		{"пароль1a!", errPasswordUpperCaseRequired},
	}

	for _, c := range cases {
		assert.ErrorIsf(t, validatePassword(c.pw), c.want, "password %q", c.pw)
	}
}

func TestValidatePassword_AcceptsStrongSecrets(t *testing.T) {
	for _, pw := range []string{
		"Claude1234$",
		"Aa1!aaaa",
		"Пароль1Aa!",              // non-ASCII is fine alongside the ASCII classes
		strings.Repeat("Aa1!", 8), // exactly at the ceiling
	} {
		assert.NoErrorf(t, validatePassword(pw), "password %q", pw)
	}
}

func TestAuthLogin_TrimsPasswordBeforeValidating(t *testing.T) {
	repo := newFakeAuthRepo()
	as := newService(t, repo, &fakeUserRepo{}, nil)

	_, err := as.AuthLogin(event.LoginEvent{Username: "u", Password: "            "}, security.PSK{})
	assert.ErrorIs(t, err, errEmptyPassword, "whitespace is not a password")
}

func TestAuthLogin_SurroundingWhitespaceIsIgnored(t *testing.T) {
	repo := newFakeAuthRepo()
	as := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "  Claude1234$  "}, security.PSK{})
	require.NoError(t, err)

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.Len(t, repo.authCalls, 1)
	assert.Equal(t, "alice:Claude1234$", repo.authCalls[0],
		"the trimmed password must be what unlocks the database")
}

func TestAuthLogin_WrongCredentialsAreRejected(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.authErr = errors.New("wrong password")
	users := &fakeUserRepo{}

	as := newService(t, repo, users, nil)

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	assert.Error(t, err)
	assert.False(t, as.IsAuthenticated(), "a failed login must not mark the session authenticated")

	created, _ := users.snapshot()
	assert.Empty(t, created, "a failed login must not create an account")
}

func TestAuthLogin_FirstLoginCreatesOwnerAndUser(t *testing.T) {
	repo := newFakeAuthRepo()
	users := &fakeUserRepo{}
	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	resp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{1, 2, 3})
	require.NoError(t, err)
	assert.Equal(t, testNodeID, resp.ID)
	assert.True(t, as.IsAuthenticated())

	created, updated := users.snapshot()
	require.Len(t, created, 1)
	assert.Equal(t, defaultUsername, created[0].Username, "the login must not become the public name")
	assert.NotEmpty(t, created[0].Id)

	require.Len(t, updated, 1)
	assert.Equal(t, testNodeID, updated[0].NodeId, "the account must be bound to this node")
	assert.Equal(t, created[0].Id, updated[0].Id, "the same identity must be carried through")
}

func TestAuthLogin_FirstLoginHandsOutARecoveryPhrase(t *testing.T) {
	repo := newFakeAuthRepo()
	users := &fakeUserRepo{}
	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	resp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	assert.Equal(t, "recovery phrase for alice:Claude1234$", resp.RecoveryPhrase)
}

func TestAuthLogin_LaterLoginHasNoPhrase(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	as := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID})

	resp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	assert.Empty(t, resp.RecoveryPhrase, "only a sign-up hands out the phrase")
	assert.Zero(t, repo.phraseCalls)
}

func TestAuthLogin_FirstLoginWithoutRecoveryHasNoPhrase(t *testing.T) {
	repo := newFakeAuthRepo()
	as := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID})

	resp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	require.NoError(t, err)
	assert.Empty(t, resp.RecoveryPhrase)
	assert.Zero(t, repo.phraseCalls, "a password-only account never gets a phrase")
}

func TestAuthLogin_RecoveryPhraseSetsANewLoginAndPassword(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	users := &fakeUserRepo{}
	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	resp, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: "twenty four words", Username: "carol", Password: "Copper-Island-24-Vivid"}, security.PSK{})
	require.NoError(t, err)
	assert.Equal(t, "recovery phrase for carol:Copper-Island-24-Vivid", resp.RecoveryPhrase, "the old phrase is dead, so a new one is shown")
	assert.Equal(t, []string{"phrase->carol:Copper-Island-24-Vivid"}, repo.authCalls)
	assert.Equal(t, "alice", repo.GetOwner().Login, "the first login keeps salting the wallet")
	assert.True(t, as.IsAuthenticated())

	_, err = as.AuthLogin(event.LoginEvent{RecoveryPhrase: "twenty four words", Username: "carol", Password: "weak"}, security.PSK{})
	assert.ErrorIs(t, err, errMinPasswordLength, "the new password follows the same rules")
}

func TestAuthLogin_NewPasswordChangesThePassword(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	as := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$", NewPassword: "weak"}, security.PSK{})
	assert.ErrorIs(t, err, errMinPasswordLength, "the new password follows the same rules")
	assert.Empty(t, repo.authCalls)

	resp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$", NewLogin: "carol", NewPassword: " Copper-Island-24-Vivid "}, security.PSK{})
	require.NoError(t, err)
	assert.Equal(t, []string{"alice:Claude1234$->carol:Copper-Island-24-Vivid"}, repo.authCalls)
	assert.Empty(t, resp.RecoveryPhrase, "changing the password turns the phrase off")
	assert.Zero(t, repo.phraseCalls)
	assert.Equal(t, "alice", repo.GetOwner().Login, "the first login keeps salting the wallet")
	assert.True(t, as.IsAuthenticated())
}

func TestAuthLogin_RefusesANewPasswordThatIsEasyToGuess(t *testing.T) {
	for name, message := range map[string]event.LoginEvent{
		"a sign-up": {Username: "alice", Password: "Claude1234$"},
		"a change":  {Username: "alice", Password: "Claude1234$", NewLogin: "carol", NewPassword: "Summer2026!"},
		"a phrase":  {Username: "carol", Password: "Summer2026!", RecoveryPhrase: "twenty four words"},
	} {
		repo := newFakeAuthRepo()
		repo.isSignUp = true
		_, err := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID}).AuthLogin(message, security.PSK{})
		assert.ErrorIs(t, err, errPasswordEasyToGuess, name)
		assert.Empty(t, repo.authCalls, name)
	}

	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice"}
	_, err := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID}).
		AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	assert.NoError(t, err, "an account that exists still logs in")
}

func TestAuthLogin_NewLoginNeedsANewPassword(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	as := newService(t, repo, &fakeUserRepo{}, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$", NewLogin: "carol"}, security.PSK{})
	assert.ErrorIs(t, err, errEmptyPassword, "a new login alone is not a plain login")
	assert.Empty(t, repo.authCalls)
}

func TestAuthLogin_OwnerKeepsTheLogin(t *testing.T) {
	t.Run("a first login stores the login on the owner, not on the profile", func(t *testing.T) {
		repo := newFakeAuthRepo()
		users := &fakeUserRepo{}
		as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

		_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
		require.NoError(t, err)

		assert.Equal(t, "alice", repo.GetOwner().Login)
		created, updated := users.snapshot()
		require.Len(t, created, 1)
		assert.Equal(t, defaultUsername, created[0].Username)
		require.Len(t, updated, 1)
		assert.NotEqual(t, "alice", updated[0].Username, "the login never reaches the profile")
	})

	t.Run("an owner stored without the login gets it on login", func(t *testing.T) {
		repo := newFakeAuthRepo()
		repo.owner = domain.Owner{UserId: "existing-id", CreatedAt: time.Now().Add(-time.Hour)}
		users := &fakeUserRepo{}
		as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

		_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
		require.NoError(t, err)

		owner := repo.GetOwner()
		assert.Equal(t, "alice", owner.Login)
		assert.Equal(t, "existing-id", owner.UserId, "the owner is updated, not replaced")
		created, _ := users.snapshot()
		assert.Empty(t, created)
	})

	t.Run("a changed login opens the store but keeps the stored one: it salts the wallet", func(t *testing.T) {
		repo := newFakeAuthRepo()
		repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
		users := &fakeUserRepo{}
		as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

		_, err := as.AuthLogin(event.LoginEvent{Username: "bob", Password: "Claude1234$"}, security.PSK{})
		require.NoError(t, err)
		assert.True(t, as.IsAuthenticated())
		assert.Equal(t, "alice", repo.GetOwner().Login)
		assert.Equal(t, "existing-id", repo.GetOwner().UserId)
	})
}

func TestAuthLogin_ReturningOwnerIsNotRecreated(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	users := &fakeUserRepo{}

	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	require.NoError(t, err)

	created, updated := users.snapshot()
	assert.Empty(t, created, "an existing owner must not be created again")
	require.Len(t, updated, 1)
	assert.Equal(t, "existing-id", updated[0].Id)
}

func TestAuthLogin_ReloginKeepsRenamedProfileUsername(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.owner = domain.Owner{UserId: "existing-id", Login: "alice", CreatedAt: time.Now().Add(-time.Hour)}
	users := &fakeUserRepo{}

	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	require.NoError(t, err)

	_, updated := users.snapshot()
	require.Len(t, updated, 1)
	// The login refresh must not carry the owner's login name: the user
	// repo's merge-style Update keeps the profile's (possibly renamed)
	// username, which a non-empty value here would clobber.
	assert.Empty(t, updated[0].Username)
}

func TestAuthLogin_OwnerCreationFailureAborts(t *testing.T) {
	repo := newFakeAuthRepo()
	repo.setErr = errors.New("disk full")
	users := &fakeUserRepo{}

	as := newService(t, repo, users, nil)

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	assert.Error(t, err)
	assert.False(t, as.IsAuthenticated())
}

func TestAuthLogin_UserCreationFailureAborts(t *testing.T) {
	repo := newFakeAuthRepo()
	users := &fakeUserRepo{createErr: errors.New("storage full")}

	as := newService(t, repo, users, nil)

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	assert.Error(t, err)
	assert.False(t, as.IsAuthenticated())
}

func TestAuthLogin_SecondLoginChecksTheStoreAgain(t *testing.T) {
	repo := newFakeAuthRepo()
	users := &fakeUserRepo{}
	as := newService(t, repo, users, &domain.AuthNodeInfo{ID: testNodeID})

	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
	require.NoError(t, err)

	repo.authErr = errors.New("wrong username or password")
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Wrong1234$"}, security.PSK{})
	require.Error(t, err)
	assert.Len(t, repo.authCalls, 2)
	assert.True(t, as.IsAuthenticated(), "a failed second login keeps the owner signed in")

	as.Reset()
	assert.False(t, as.IsAuthenticated())
}

func TestAuthLogin_CancelledStartupAborts(t *testing.T) {
	repo := newFakeAuthRepo()
	ctx, cancel := context.WithCancel(context.Background())

	ready := make(chan domain.AuthNodeInfo)
	as := NewAuthService(ctx, repo, &fakeUserRepo{}, ready)

	go func() {
		<-ready // absorb the request, then never answer
		cancel()
	}()

	done := make(chan error, 1)
	go func() {
		_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Claude1234$"}, security.PSK{})
		done <- err
	}()

	select {
	case err := <-done:
		assert.Error(t, err, "a cancelled startup must abort the login")
		assert.False(t, as.IsAuthenticated())
	case <-time.After(20 * time.Second):
		t.Fatal("login hung after node startup was cancelled")
	}
}

func TestAuthService_AccessorsAndLogout(t *testing.T) {
	repo := newFakeAuthRepo()
	_, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	repo.privKey = priv

	as := newService(t, repo, &fakeUserRepo{}, nil)

	assert.Equal(t, repo, as.Storage())
	assert.Equal(t, priv, as.PrivateKey())
	assert.False(t, as.IsAuthenticated())

	as.AuthLogout()
	repo.mu.Lock()
	defer repo.mu.Unlock()
	assert.Equal(t, 1, repo.logoutSeen, "logout must reach the storage layer")
}
