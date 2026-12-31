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
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/warpnet"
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
	as := NewAuthService(ctx, authRepo, database.NewUserRepo(db, "testnet"), ready)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case info := <-ready:
				id, err := warpnet.IDFromPublicKey(authRepo.PrivateKey().Public().(ed25519.PublicKey))
				if err != nil {
					return
				}
				info.ID = id.String() // the node comes up on the key the login left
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

// requireOwnRecord checks that the node's own user record sits on nodeId with
// a chain of the given length that lets peers follow it.
func requireOwnRecord(t *testing.T, db *local_store.DB, userId, nodeId string, links int) {
	t.Helper()
	own, err := database.NewUserRepo(db, "testnet").Get(userId)
	require.NoError(t, err)
	require.Equal(t, nodeId, own.NodeId)
	require.Len(t, own.NodeIdChanges, links)
	require.NoError(t, identity.Chain(own.NodeIdChanges).Verify(userId), "both keys sign every change")
	if links > 0 {
		require.Equal(t, nodeId, own.NodeIdChanges[links-1].To)
	}
	byNode, err := database.NewUserRepo(db, "testnet").GetByNodeID(nodeId)
	require.NoError(t, err)
	require.Equal(t, userId, byNode.Id)
}

func TestAChangeLeftUnsignedIsSignedAtTheNextLogin(t *testing.T) {
	db := newDiskStore(t)

	as, _ := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	require.NoError(t, database.NewAuthRepo(db, "testnet").ChangePassword("alice", "Olive-Tunnel-83-Fabric", "carol", "Nylon-Rocket-19-Winter"), "the process stops before the auth service signs")
	restart(db)

	as, _ = bootNode(t, db)
	relogged, err := as.AuthLogin(event.LoginEvent{Username: "carol", Password: "Nylon-Rocket-19-Winter"}, security.PSK{})
	require.NoError(t, err)
	require.NotEqual(t, signUp.ID, relogged.ID)
	requireOwnRecord(t, db, signUp.UserId, relogged.ID, 1)
	restart(db)
}

func TestRecoveryEndToEndOnARealStore(t *testing.T) {
	db := newDiskStore(t)

	as, repo := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	require.Len(t, strings.Fields(signUp.RecoveryPhrase), 24)
	userId, nodePrivateKey := signUp.UserId, repo.PrivateKey()
	requireOwnRecord(t, db, userId, signUp.ID, 0)
	restart(db)

	as, repo = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: " Nylon-Rocket-19-Winter "}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, restored.UserId, "the reset keeps the account")
	require.Len(t, strings.Fields(restored.RecoveryPhrase), 24)
	require.NotEqual(t, signUp.RecoveryPhrase, restored.RecoveryPhrase)
	require.NotEqual(t, signUp.ID, restored.ID, "the reset gives a new NodeId")
	requireOwnRecord(t, db, userId, restored.ID, 1)
	require.Equal(t, nodePrivateKey, repo.GetFirstNodePrivateKey(), "the wallet stays")
	restart(db)

	as, repo = bootNode(t, db)
	changed, err := as.AuthLogin(event.LoginEvent{Username: "carol", Password: "Nylon-Rocket-19-Winter", NewLogin: "dave", NewPassword: " Dove-Kitchen-57-Rapid "}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, changed.UserId)
	require.Empty(t, changed.RecoveryPhrase)
	require.NotEqual(t, restored.ID, changed.ID, "the change gives another NodeId")
	requireOwnRecord(t, db, userId, changed.ID, 2)
	changedKey := repo.PrivateKey()
	restart(db)

	for _, dead := range []event.LoginEvent{
		{Username: "alice", Password: "Olive-Tunnel-83-Fabric"},
		{Username: "carol", Password: "Nylon-Rocket-19-Winter"},
		{RecoveryPhrase: signUp.RecoveryPhrase, Username: "eve", Password: "Ember-Violin-42-Slice"},
		{RecoveryPhrase: restored.RecoveryPhrase, Username: "eve", Password: "Ember-Violin-42-Slice"},
	} {
		as, _ = bootNode(t, db)
		_, err = as.AuthLogin(dead, security.PSK{})
		require.Error(t, err, "%+v", dead)
		require.False(t, as.IsAuthenticated())
		require.True(t, db.IsClosed(), "a refused login leaves the store closed")
	}

	as, repo = bootNode(t, db)
	final, err := as.AuthLogin(event.LoginEvent{Username: "dave", Password: "Dove-Kitchen-57-Rapid"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, userId, final.UserId)
	require.Equal(t, changed.ID, final.ID)
	require.Equal(t, changedKey, repo.PrivateKey())
	require.Equal(t, nodePrivateKey, repo.GetFirstNodePrivateKey())
	require.Equal(t, "alice", repo.GetOwner().Login, "the first login keeps salting the wallet")
}

// A thief restores the account with a stolen phrase on another device; a new
// login and password on the owner's device win it back on a peer.
func TestTheOwnersDeviceWinsAgainstAStolenPhrase(t *testing.T) {
	device := newDiskStore(t)
	as, _ := bootNode(t, device)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	account, err := database.NewUserRepo(device, "testnet").Get(signUp.UserId)
	require.NoError(t, err)
	require.Len(t, account.NodeIdChangeKey, ed25519.PublicKeySize, "peers learn the NodeId change key with the profile")

	peer := newDiskStore(t)
	require.NoError(t, peer.Run([]byte("0123456789abcdef0123456789abcdef")))
	peerUsers := database.NewUserRepo(peer, "testnet")
	_, err = peerUsers.Create(account)
	require.NoError(t, err)
	peerIdentity := identity.NewIdentity(peerUsers)
	_, err = peerIdentity.UpdateNodeId(account)
	require.NoError(t, err)

	stolenDevice := newDiskStore(t)
	thief, thiefRepo := bootNode(t, stolenDevice)
	_, err = thief.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "eve", Password: "Ember-Violin-42-Slice"}, security.PSK{})
	require.NoError(t, err)
	finishRestore(t, thiefRepo, stolenDevice, domain.User{Id: signUp.UserId, NodeId: signUp.ID}, nil)
	restart(stolenDevice)
	thief, _ = bootNode(t, stolenDevice)
	theft, err := thief.AuthLogin(event.LoginEvent{Username: "eve", Password: "Ember-Violin-42-Slice"}, security.PSK{})
	require.NoError(t, err)
	stolen, err := database.NewUserRepo(stolenDevice, "testnet").Get(signUp.UserId)
	require.NoError(t, err)
	moved, err := peerIdentity.UpdateNodeId(stolen)
	require.NoError(t, err)
	require.Equal(t, theft.ID, moved.NodeId, "the peer believes the thief, who came first")

	restart(device)
	as, _ = bootNode(t, device)
	rescued, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", NewLogin: "carol", NewPassword: "Nylon-Rocket-19-Winter"}, security.PSK{})
	require.NoError(t, err)
	own, err := database.NewUserRepo(device, "testnet").Get(signUp.UserId)
	require.NoError(t, err)
	back, err := peerIdentity.UpdateNodeId(own)
	require.NoError(t, err)
	require.Equal(t, rescued.ID, back.NodeId)
	require.False(t, back.IsFrozen)

	_, err = peerIdentity.UpdateNodeId(stolen)
	require.ErrorIs(t, err, identity.ErrUserOfAnotherNode, "the thief does not get it again")
}

func TestASecondLoginWithAWrongPasswordIsRefused(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)

	// What the remote bridge does after a logout or a page reload.
	for _, guess := range []event.LoginEvent{
		{Username: "alice", Password: "Guess1234$"},
		{Username: "mallory", Password: "Olive-Tunnel-83-Fabric"},
		{Username: "alice", Password: "Olive-Tunnel-83-Fabric", NewLogin: "mallory", NewPassword: "Acid-Lantern-66-Mango"},
		{RecoveryPhrase: strings.Repeat("abandon ", 23) + "art", Username: "mallory", Password: "Acid-Lantern-66-Mango"},
	} {
		_, err = as.AuthLogin(guess, security.PSK{})
		require.Error(t, err, "%+v", guess)
	}
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err, "the owner still gets in")
}

func TestAWeakNewPasswordLeavesThePhraseWorking(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRecoverable: true}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	for _, weak := range []string{"", "short1!", "nouppercase1!", "NOLOWERCASE1!", "NoDigits!!", "NoSpecial123", strings.Repeat("Aa1!", 9)} {
		as, _ = bootNode(t, db)
		_, err = as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: weak}, security.PSK{})
		require.Error(t, err, "%q", weak)
		require.True(t, db.IsClosed())
	}
	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{RecoveryPhrase: signUp.RecoveryPhrase, Username: "carol", Password: "Copper-Island-24-Vivid"}, security.PSK{})
	require.NoError(t, err)
}

func TestTheLoginIsTakenAsTypedButThePasswordIsTrimmed(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	_, err := as.AuthLogin(event.LoginEvent{Username: " alice ", Password: "  Olive-Tunnel-83-Fabric\t"}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.Error(t, err, "spaces around the login are part of the secret")
	restart(db)

	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{Username: " alice ", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
}

func TestAPasswordOnlyAccountCanStillShowAPhraseLater(t *testing.T) {
	db := newDiskStore(t)
	as, repo := bootNode(t, db)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, signUp.RecoveryPhrase)

	phrase, err := repo.GetRecoveryPhrase("alice", "Olive-Tunnel-83-Fabric")
	require.NoError(t, err)
	restart(db)

	as, _ = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: phrase, Username: "carol", Password: "Nylon-Rocket-19-Winter"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, signUp.UserId, restored.UserId)
}

// finishRestore writes what the restore takes from peers, as the restore
// handler does: the user, its chain, the key peers know, the owner last.
func finishRestore(t *testing.T, repo *database.AuthRepo, db *local_store.DB, user domain.User, key ed25519.PrivateKey) {
	t.Helper()
	if key != nil {
		require.NoError(t, repo.SetNodePrivateKey(key))
	}
	require.NoError(t, repo.SetNodeIdChanges(user.NodeIdChanges))
	_, err := database.NewUserRepo(db, "testnet").Create(user)
	require.NoError(t, err)
	owner := repo.GetOwner()
	owner.UserId, owner.RedundantUserID, owner.CreatedAt = user.Id, user.Id, user.CreatedAt
	_, err = repo.SetOwner(owner)
	require.NoError(t, err)
}

func TestARestoreByPairWaitsForPeersAndNeverSignsUp(t *testing.T) {
	oldDevice := newDiskStore(t)
	as, _ := bootNode(t, oldDevice)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	restart(oldDevice)

	db := newDiskStore(t)
	as, _ = bootNode(t, db)
	restoring, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRestore: true}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, restoring.UserId, "the account is not known until peers answer")
	require.Empty(t, restoring.RecoveryPhrase)
	require.True(t, as.IsAuthenticated(), "the node runs to ask peers")
	_, err = database.NewUserRepo(db, "testnet").GetByNodeID(restoring.ID)
	require.ErrorIs(t, err, database.ErrUserNotFound, "no new user is made")
	restart(db)

	as, repo := bootNode(t, db)
	resumed, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, resumed.UserId, "a login into a store that is being restored goes on restoring")

	v2, err := repo.DeriveNodePrivateKey()
	require.NoError(t, err)
	finishRestore(t, repo, db, domain.User{Id: signUp.UserId, NodeId: signUp.ID, Username: "alice"}, v2)
	restart(db)

	as, _ = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, signUp.UserId, restored.UserId)
	require.Equal(t, signUp.ID, restored.ID, "the node comes back on the NodeId peers know")
	requireOwnRecord(t, db, signUp.UserId, signUp.ID, 0)
}

func TestARestoreByPhraseSignsTheChangeAfterThePeersChain(t *testing.T) {
	oldDevice := newDiskStore(t)
	as, _ := bootNode(t, oldDevice)
	signUp, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	restart(oldDevice)
	as, oldRepo := bootNode(t, oldDevice)
	changed, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", NewLogin: "carol", NewPassword: "Nylon-Rocket-19-Winter"}, security.PSK{})
	require.NoError(t, err)
	chain, err := oldRepo.GetNodeIdChanges()
	require.NoError(t, err)
	require.Len(t, chain, 1)
	phrase, err := oldRepo.GetRecoveryPhrase("carol", "Nylon-Rocket-19-Winter")
	require.NoError(t, err)
	restart(oldDevice)

	db := newDiskStore(t)
	as, repo := bootNode(t, db)
	restoring, err := as.AuthLogin(event.LoginEvent{RecoveryPhrase: phrase, Username: "dave", Password: "Dove-Kitchen-57-Rapid"}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, restoring.UserId)
	require.Len(t, strings.Fields(restoring.RecoveryPhrase), 24)
	require.NotEqual(t, changed.ID, restoring.ID, "the new pair moves the node on")

	finishRestore(t, repo, db, domain.User{Id: signUp.UserId, NodeId: changed.ID, NodeIdChanges: chain}, nil)
	restart(db)

	as, _ = bootNode(t, db)
	restored, err := as.AuthLogin(event.LoginEvent{Username: "dave", Password: "Dove-Kitchen-57-Rapid"}, security.PSK{})
	require.NoError(t, err)
	require.Equal(t, signUp.UserId, restored.UserId)
	require.Equal(t, restoring.ID, restored.ID)
	requireOwnRecord(t, db, signUp.UserId, restored.ID, 2)
}

func TestALoginAfterARestoreCutShortNeverSignsUp(t *testing.T) {
	db := newDiskStore(t)
	require.NoError(t, database.NewAuthRepo(db, "testnet").RestoreAccess("", "alice", "Olive-Tunnel-83-Fabric"), "the node dies before the auth service goes on")
	restart(db)

	as, _ := bootNode(t, db)
	resumed, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	require.Empty(t, resumed.UserId)
}

func TestARestoreByPairIsRefusedOnADeviceWithAnAccount(t *testing.T) {
	db := newDiskStore(t)
	as, _ := bootNode(t, db)
	_, err := as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric"}, security.PSK{})
	require.NoError(t, err)
	restart(db)

	as, _ = bootNode(t, db)
	_, err = as.AuthLogin(event.LoginEvent{Username: "alice", Password: "Olive-Tunnel-83-Fabric", IsRestore: true}, security.PSK{})
	require.ErrorIs(t, err, database.ErrAccountExists)
}
