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
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/require"
)

// bootNode stands for one run of the node on an on-disk store: a fresh auth
// service whose node comes up on every login, as remote-member.go does.
func bootNode(t *testing.T, db *local_store.DB) (*AuthService, *database.AuthRepo) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	authRepo := database.NewAuthRepo(db, "testnet")
	ready := make(chan domain.AuthNodeInfo)
	as := NewAuthService(ctx, authRepo, database.NewUserRepo(db), ready)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case info := <-ready:
				info.ID = testNodeID
				select {
				case <-ctx.Done():
					return
				case ready <- info:
				}
			}
		}
	}()
	return as, authRepo
}

func newDiskStore(t *testing.T) *local_store.DB {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	return db
}

func restart(db *local_store.DB) { db.Close() }

func TestRecoveryEndToEndOnARealStore(t *testing.T) {
	db := newDiskStore(t)

	as, repo := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	require.Len(t, strings.Fields(signUp.RecoveryPhrase), 24)
	userId, nodeKey := signUp.UserId, repo.PrivateKey()
	restart(db)

	as, repo = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: " New1234$ "}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, restored.UserId, "the reset keeps the account")
	require.Len(t, strings.Fields(restored.RecoveryPhrase), 24)
	require.NotEqual(t, signUp.RecoveryPhrase, restored.RecoveryPhrase)
	require.Equal(t, nodeKey, repo.PrivateKey())
	restart(db)

	as, _ = bootNode(t, db)
	changed, err := as.AuthLogin(event.LoginEvent{Username: "carol", Password: "New1234$", NewLogin: "dave", NewPassword: " Dave1234$ "}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, changed.UserId)
	require.Empty(t, changed.RecoveryPhrase)
	restart(db)

	for _, dead := range []event.LoginEvent{
		{Username: "alice", Password: "Old1234$"},
		{Username: "carol", Password: "New1234$"},
		{RecoveryPhrase: signUp.RecoveryPhrase, Username: "eve", Password: "Eve12345$"},
		{RecoveryPhrase: restored.RecoveryPhrase, Username: "eve", Password: "Eve12345$"},
	} {
		as, _ = bootNode(t, db)
		_, err = as.AuthLogin(dead, security.PSK{})
		require.Error(t, err, "%+v", dead)
		require.False(t, as.IsAuthenticated())
		require.True(t, db.IsClosed(), "a refused login leaves the store closed")
	}

	as, repo = bootNode(t, db)
	final, err := as.AuthLogin(event.LoginEvent{Username: "dave", Password: "Dave1234$"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, final.UserId)
	require.Equal(t, nodeKey, repo.PrivateKey())
	require.Equal(t, "alice", repo.GetOwner().Login, "the first login keeps salting the wallet")
}

func TestASecondLoginWithAWrongPasswordIsRefused(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)

	// What the remote bridge does after a logout or a page reload.
	for _, guess := range []event.LoginEvent{
		{Username: "alice", Password: "Guess1234$"},
		{Username: "mallory", Password: "Old1234$"},
		{Username: "alice", Password: "Old1234$", NewLogin: "mallory", NewPassword: "Evil1234$"},
		{RecoveryPhrase: strings.Repeat("abandon ", 23) + "art", Username: "mallory", Password: "Evil1234$"},
	} {
		_, err = as.AuthLogin(guess, security.PSK{})
		require.Error(t, err, "%+v", guess)
	}
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$"}, security.PSK{})
	require.NoError(t, err, "the owner still gets in")
}

func TestAWeakNewPasswordLeavesThePhraseWorking(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	for _, weak := range []string{"", "short1!", "nouppercase1!", "NOLOWERCASE1!", "NoDigits!!", "NoSpecial123", strings.Repeat("Aa1!", 9)} {
		as, _ = bootNode(t, db)
		_, err = as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: weak}, security.PSK{})
		require.Error(t, err, "%q", weak)
		require.True(t, db.IsClosed())
	}
	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: "Strong1234$"}, security.PSK{})
	require.NoError(t, err)
}

func TestTheLoginIsTakenAsTypedButThePasswordIsTrimmed(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	_, err := as.AuthLogin(event.LoginEvent{Username: " alice ", Password: "  Old1234$\t"}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$"}, security.PSK{})
	require.Error(t, err, "spaces around the login are part of the secret")
	restart(db)

	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{Username: " alice ", Password: "Old1234$"}, security.PSK{})
	require.NoError(t, err)
}

func TestAPasswordOnlyAccountCanStillShowAPhraseLater(t *testing.T) {
	db := newDiskStore(t)
	as, repo := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Old1234$"}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, signUp.RecoveryPhrase)

	phrase, err := repo.GetRecoveryPhrase("alice", "Old1234$")
	require.NoError(t, err)
	restart(db)

	as, _ = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: phrase, Username: "carol", Password: "New1234$"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, signUp.UserId, restored.UserId)
}
