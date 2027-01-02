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
package recovery

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/stretchr/testify/require"
)

const (
	crashScenarioEnv = "WARPNET_TEST_CRASH_SCENARIO"
	crashDirEnv      = "WARPNET_TEST_CRASH_DIR"
	crashWriteEnv    = "WARPNET_TEST_CRASH_WRITE"
	crashMessage     = "the process dies after write"

	deviceDir = "device"
	friendDir = "friend"
)

var errFault = errors.New("the disk failed")

// interruption is an operation that a crash or a failing disk may stop anywhere.
type interruption struct {
	name      string
	isOnEmpty bool // it runs on a device that has no account yet
	// hasOldRecords: an older version kept the node private keys of two changes
	hasOldRecords bool
	// isStray: version 0.8.166 left the account on the NodeId of secondPair
	isStray bool
	// isOldAccount: the first version made the account and kept no node private key
	isOldAccount bool
	// prepare runs on the device before the interrupted part
	prepare func(t *testing.T, d, friend *device)
	run     func(d, friend *device) error
	// restoreBy starts the same operation again on an empty device
	restoreBy event.LoginEvent
	pairs     []pair // one of them must open the account afterwards
}

// isOnOldStore: an older version made the store.
func (i interruption) isOnOldStore() bool {
	return i.hasOldRecords || i.isOldAccount || i.isStray
}

func listInterruptions(t *testing.T) []interruption {
	t.Helper()
	phrase := buildPhrase(t, firstPair)
	restoreWith := func(ev event.LoginEvent) func(d, friend *device) error {
		return func(d, friend *device) error { return tryRestore(d, friend, ev) }
	}
	login := func(ev event.LoginEvent) func(d, friend *device) error {
		return func(d, _ *device) error {
			_, err := d.login(ev)
			return err
		}
	}
	return []interruption{
		{
			name:  "password change",
			run:   login(firstPair.toChange(secondPair)),
			pairs: []pair{secondPair, firstPair},
		},
		{
			name:          "password change on an older store",
			hasOldRecords: true,
			run:           login(firstPair.toChange(secondPair)),
			pairs:         []pair{secondPair, firstPair},
		},
		{
			name:         "password change of an old account",
			isOldAccount: true,
			run:          login(firstPair.toChange(secondPair)),
			pairs:        []pair{secondPair, firstPair},
		},
		{
			name:    "login after a change cut short by version 0.8.166",
			isStray: true,
			run:     login(firstPair.toLogin()),
			pairs:   []pair{firstPair},
		},
		{
			name:  "password recovery",
			run:   login(secondPair.toPhraseRestore(phrase)),
			pairs: []pair{secondPair, firstPair},
		},
		{
			name:      "account recovery by pair",
			isOnEmpty: true,
			run:       restoreWith(firstPair.toPairRestore()),
			restoreBy: firstPair.toPairRestore(),
			pairs:     []pair{firstPair},
		},
		{
			name:      "account recovery by phrase",
			isOnEmpty: true,
			run:       restoreWith(secondPair.toPhraseRestore(phrase)),
			restoreBy: secondPair.toPhraseRestore(phrase),
			pairs:     []pair{secondPair},
		},
		{
			name:      "first login after an account recovery",
			isOnEmpty: true,
			prepare: func(t *testing.T, d, friend *device) {
				require.NoError(t, tryRestore(d, friend, secondPair.toPhraseRestore(phrase)))
			},
			run:       login(secondPair.toLogin()),
			restoreBy: secondPair.toPhraseRestore(phrase),
			pairs:     []pair{secondPair},
		},
	}
}

func buildPhrase(t *testing.T, p pair) string {
	t.Helper()
	storeKey, err := security.DeriveDatabaseKey(p.login, p.password)
	require.NoError(t, err)
	phrase, err := security.EncodeMnemonic(storeKey)
	require.NoError(t, err)
	return phrase
}

// tryRestore is recoverOnNewDevice up to the second login, for a run that may fail.
func tryRestore(d, friend *device, restoreBy event.LoginEvent) error {
	if _, err := d.login(restoreBy); err != nil {
		return err
	}
	return tryRestoreFromPeers(d, friend)
}

func tryRestoreFromPeers(d, friend *device) error {
	if err := d.discover(friend); err != nil {
		return err
	}
	var found, restored event.RestoreResponse
	if err := d.call(event.PRIVATE_POST_RESTORE, event.RestoreEvent{}, &found); err != nil {
		return err
	}
	if len(found.Candidates) == 0 {
		return errors.New("no peer knows the account")
	}
	pick := event.RestoreEvent{UserId: found.Candidates[0].User.Id}
	return d.call(event.PRIVATE_POST_RESTORE, pick, &restored)
}

// world is the disks of the owner and of a friend right before the operation.
type world struct {
	dir string
	acc account
}

// The days a world lives through. Virtual time starts over in every test bubble.
const (
	dayOfSignUp = iota
	dayOfInterruption
	dayOfRecovery
)

func runOnDay(t *testing.T, day int, test func(t *testing.T, n *network)) {
	t.Helper()
	runInBubble(t, func(t *testing.T, n *network) {
		time.Sleep(time.Duration(day) * 24 * time.Hour)
		test(t, n)
	})
}

func buildWorld(t *testing.T, i interruption) world {
	t.Helper()
	w := world{dir: t.TempDir()}
	runOnDay(t, dayOfSignUp, func(t *testing.T, n *network) {
		friend := startDevice(t, n, filepath.Join(w.dir, friendDir))
		createAccount(t, friend, friendPair)
		d := startDevice(t, n, filepath.Join(w.dir, deviceDir))
		if i.isOldAccount {
			w.acc = createOldAccount(t, d, firstPair, nil)
		} else {
			w.acc, _ = createAccount(t, d, firstPair)
		}
		befriend(t, d, &w.acc, friend)
		d.shutdown()
		if i.hasOldRecords {
			for _, change := range []event.LoginEvent{firstPair.toChange(thirdPair), thirdPair.toChange(firstPair)} {
				d = startDevice(t, n, filepath.Join(w.dir, deviceDir))
				_, err := d.login(change)
				require.NoError(t, err)
				requireFollowedTo(t, friend, d, w.acc)
				if change.NewLogin == firstPair.login {
					keepKeysAsOlderVersions(t, d)
				}
				d.shutdown()
			}
		}
		if i.isStray {
			d = startDevice(t, n, filepath.Join(w.dir, deviceDir))
			_, err := d.login(firstPair.toLogin())
			require.NoError(t, err)
			leaveOnStrayNodeId(t, d, w.acc, friend)
			d.shutdown()
		}
		if !i.isOnEmpty {
			return
		}
		require.NoError(t, os.RemoveAll(filepath.Join(w.dir, deviceDir)))
		if i.prepare != nil {
			d = startDevice(t, n, filepath.Join(w.dir, deviceDir))
			i.prepare(t, d, friend)
		}
	})
	return w
}

// keepKeysAsOlderVersions puts the node private keys where the versions before the
// linked list kept them.
func keepKeysAsOlderVersions(t *testing.T, d *device) {
	t.Helper()
	records := local_store.NewPrefixBuilder(database.AuthRepoName)
	keys := d.repo.ListNodePrivateKeys()
	require.Len(t, keys, 3)
	require.NoError(t, d.disk.Set(records.AddRootID("NODE_KEY").Build(), keys[0]))
	oldKeys, err := json.Marshal([]ed25519.PrivateKey{keys[2], keys[1]})
	require.NoError(t, err)
	require.NoError(t, d.disk.Set(records.AddRootID("OLD_NODE_KEYS").Build(), oldKeys))
	for _, id := range []string{"HEAD", "1", "2", "3"} {
		recordKey := records.AddRootID("NODE_KEYS").AddParentId(id).Build()
		_, err := d.disk.Get(recordKey)
		require.NoError(t, err)
		require.NoError(t, d.disk.Delete(recordKey))
	}
	require.Equal(t, keys, d.repo.ListNodePrivateKeys())
}

// leaveOnStrayNodeId makes the store that version 0.8.166 left when a change to
// secondPair stopped before the store was encrypted anew: the login with firstPair then
// told the peers of the NodeId of secondPair.
func leaveOnStrayNodeId(t *testing.T, d *device, acc account, peers ...*device) {
	t.Helper()
	strayStoreKey, err := security.DeriveDatabaseKey(secondPair.login, secondPair.password)
	require.NoError(t, err)
	strayKey, err := security.DeriveNodePrivateKey(strayStoreKey, networkName)
	require.NoError(t, err)
	ownKey := d.repo.PrivateKey()

	nodeIdChangeKey, err := d.repo.GetNodeIdChangeKey()
	require.NoError(t, err)
	chain, err := identity.Chain(nil).Extend(acc.userId, nodeIdChangeKey, ownKey, strayKey)
	require.NoError(t, err)
	require.NoError(t, d.repo.SetNodeIdChanges(chain))
	for _, device := range append(peers, d) {
		user, err := device.users.Get(acc.userId)
		require.NoError(t, err)
		user.NodeId, user.NodeIdChanges = chain[0].To, chain
		moved, err := identity.NewIdentity(device.users).UpdateNodeId(user)
		require.NoError(t, err)
		require.Equal(t, chain[0].To, moved.NodeId)
	}

	records := local_store.NewPrefixBuilder(database.AuthRepoName)
	oldKeys, err := json.Marshal([]ed25519.PrivateKey{ownKey})
	require.NoError(t, err)
	require.NoError(t, d.disk.Set(records.AddRootID("OLD_NODE_KEYS").Build(), oldKeys))
	require.NoError(t, d.disk.Set(records.AddRootID("NODE_KEY").Build(), strayKey))
	for _, id := range []string{"HEAD", "1"} {
		require.NoError(t, d.disk.Delete(records.AddRootID("NODE_KEYS").AddParentId(id).Build()))
	}
	require.Equal(t, []ed25519.PrivateKey{strayKey, ownKey}, d.repo.ListNodePrivateKeys())
}

func (w world) copy(t *testing.T) world {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(w.dir)))
	return world{dir: dir, acc: w.acc}
}

func (w world) startFriend(t *testing.T, n *network) *device {
	t.Helper()
	friend := startDevice(t, n, filepath.Join(w.dir, friendDir))
	_, err := friend.login(friendPair.toLogin())
	require.NoError(t, err)
	return friend
}

// play runs the operation with hooks on the owner's store. The app recovers from a
// panic in a request, so here it is only a failure.
func (w world) play(t *testing.T, i interruption, before func(string) error, after func(string)) (err error) {
	t.Helper()
	runOnDay(t, dayOfInterruption, func(t *testing.T, n *network) {
		friend := w.startFriend(t, n)
		d := startDeviceOn(t, n, filepath.Join(w.dir, deviceDir), func(disk *local_store.DB) store {
			return &tappedStore{DB: disk, before: before, after: after}
		})
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		err = i.run(d, friend)
	})
	return err
}

// requireNotLost checks that whatever the interrupted operation left, its user gets
// the account back: on this device, and on an empty one if this device dies next.
func (w world) requireNotLost(t *testing.T, i interruption) {
	t.Helper()
	runOnDay(t, dayOfRecovery, func(t *testing.T, n *network) {
		friend := w.startFriend(t, n)
		dir := filepath.Join(w.dir, deviceDir)

		var (
			d         *device
			current   pair
			loginErrs []error
		)
		for _, candidate := range i.pairs {
			d = startDevice(t, n, dir)
			if d.disk.IsFirstRun() {
				break // the app offers a sign-up or a restore
			}
			_, err := d.login(candidate.toLogin())
			if err == nil {
				current = candidate
				break
			}
			loginErrs = append(loginErrs, err)
			d.shutdown()
		}
		if current == (pair{}) {
			require.True(t, i.isOnEmpty, "THE ACCOUNT IS LOST: no login and password open it: %v", loginErrs)
			d.shutdown()
			d = startDevice(t, n, dir)
			_, err := d.login(i.restoreBy)
			require.NoError(t, err, "THE ACCOUNT IS LOST: the restore does not start again")
			current = i.pairs[0]
		}
		if d.repo.GetOwner().UserId == "" {
			require.True(t, i.isOnEmpty)
			require.NoError(t, tryRestoreFromPeers(d, friend), "THE ACCOUNT IS LOST: the restore does not go on")
			d.shutdown()
			d = startDevice(t, n, dir)
			_, err := d.login(current.toLogin())
			require.NoError(t, err)
		}
		requireAccount(t, d, w.acc)
		if !i.isOnEmpty {
			requireWallet(t, d, w.acc)
		}
		requireFollowedTo(t, friend, d, w.acc)

		var recovery event.RecoveryPhraseResponse
		ask := event.GetRecoveryPhraseEvent{Login: current.login, Password: current.password}
		require.NoError(t, d.call(event.PRIVATE_GET_SETTINGS_RECOVERY, ask, &recovery))
		d.shutdown()
		if i.isOnEmpty {
			return
		}

		// now the device is lost for good
		isStillOld := i.isOldAccount && current == firstPair
		require.Equal(t, isStillOld, recovery.IsOnlyForThisDevice, "THE ACCOUNT IS LOST: another device does not find it by the phrase")
		d = recoverOnNewDevice(t, n, friend, w.acc, current.toPairRestore(), event.RestoreEvent{IsOldAccount: isStillOld})
		d.shutdown()
	})
}

// Each interruption stops at every operation in turn, which takes hundreds of logins.
// With -short only crashes on a current store are made, and -race makes only the stops of
// isDangerous on a device with an account. Run without them to make every stop.
func TestACrashNeverLosesTheAccount(t *testing.T) {
	if os.Getenv(crashScenarioEnv) != "" {
		t.Skip("this is the process that dies")
	}
	for _, i := range listInterruptions(t) {
		if (testing.Short() || isSlow) && i.isOnEmpty || testing.Short() && i.isOnOldStore() {
			continue
		}
		t.Run(i.name, func(t *testing.T) {
			t.Parallel()
			takeSlot(t)
			w := buildWorld(t, i)
			var operations []string
			require.NoError(t, w.copy(t).play(t, i, nil, func(operation string) {
				if writes[operation] {
					operations = append(operations, operation)
				}
			}))
			require.NotEmpty(t, operations)

			for index, operation := range operations {
				if isSlow && !isDangerous(operations, index) {
					continue
				}
				t.Run(fmt.Sprintf("after write %d %s", index+1, operation), func(t *testing.T) {
					crashed := w.copy(t)
					crashed.die(t, i, index+1)
					crashed.requireNotLost(t, i)
				})
			}
		})
	}
}

// isDangerous picks the change of the encryption key and the writes next to it, where the
// login and password, the key of the store and the key of the node may part. An operation
// that does not change it is dangerous from its start. To open the store changes nothing.
func isDangerous(operations []string, index int) bool {
	var changes []int
	for i, operation := range operations {
		if writes[operation] && operation != "Run" {
			changes = append(changes, i)
		}
	}
	keyChange := max(slices.Index(changes, slices.Index(operations, "ChangeEncryptionKey")), 0)
	position := slices.Index(changes, index)
	return position >= 0 && position >= keyChange-1 && position <= keyChange+1
}

// die runs the operation in another process, which kills itself after the write.
func (w world) die(t *testing.T, i interruption, write int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDyingProcess$")
	cmd.Env = append(os.Environ(), crashScenarioEnv+"="+i.name, crashDirEnv+"="+w.dir, crashWriteEnv+"="+strconv.Itoa(write))
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr, "%s", output)
	require.Contains(t, string(output), crashMessage)
}

func TestDyingProcess(t *testing.T) {
	name := os.Getenv(crashScenarioEnv)
	if name == "" {
		t.Skip("only TestACrashNeverLosesTheAccount runs it")
	}
	deadlyWrite, err := strconv.Atoi(os.Getenv(crashWriteEnv))
	require.NoError(t, err)
	w := world{dir: os.Getenv(crashDirEnv)}
	for _, i := range listInterruptions(t) {
		if i.name != name {
			continue
		}
		var count atomic.Int64
		_ = w.play(t, i, nil, func(operation string) {
			if !writes[operation] || count.Add(1) != int64(deadlyWrite) {
				return
			}
			fmt.Println(crashMessage, deadlyWrite, operation)
			self, err := os.FindProcess(os.Getpid())
			if err == nil {
				_ = self.Kill()
			}
			for {
				runtime.Gosched()
			}
		})
	}
	t.Fatal("the process outlived the crash")
}

func TestAFailingDiskNeverLosesTheAccount(t *testing.T) {
	if testing.Short() {
		t.Skip("a crash leaves the same on the disk")
	}
	for _, i := range listInterruptions(t) {
		if isSlow && (i.isOnEmpty || i.isOnOldStore()) {
			continue
		}
		t.Run(i.name, func(t *testing.T) {
			t.Parallel()
			takeSlot(t)
			w := buildWorld(t, i)
			var operations []string
			require.NoError(t, w.copy(t).play(t, i, func(operation string) error {
				operations = append(operations, operation)
				return nil
			}, nil))

			for index, operation := range operations {
				if isSlow && !isDangerous(operations, index) {
					continue
				}
				t.Run(fmt.Sprintf("operation %d %s", index+1, operation), func(t *testing.T) {
					failed := w.copy(t)
					var count atomic.Int64
					_ = failed.play(t, i, func(string) error {
						if count.Add(1) == int64(index)+1 {
							return errFault
						}
						return nil
					}, nil)
					failed.requireNotLost(t, i)
				})
			}
		})
	}
}
