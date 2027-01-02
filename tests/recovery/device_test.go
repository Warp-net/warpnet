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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/member/auth"
	"github.com/Warp-net/warpnet/core/handler"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/restore"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/dgraph-io/badger/v4/y"
	"github.com/stretchr/testify/require"
)

const networkName = "testnet"

// network carries requests between the devices of a test in place of libp2p.
type network struct {
	mx      sync.RWMutex
	devices map[string]*device // by NodeId

	// tasks run outside the synctest bubble
	tasks chan func()
	done  chan struct{}
}

// startCompressor makes the one compressor all of badger shares. Made in a bubble, it
// would belong to it.
var startCompressor = sync.OnceFunc(func() {
	compressed, err := y.ZSTDCompress(nil, []byte("warpnet"), 1)
	if err != nil {
		panic(err)
	}
	if _, err = y.ZSTDDecompress(nil, compressed); err != nil {
		panic(err)
	}
})

// slots limits the tests that keep stores open at once. Windows takes two gigabytes of
// the disk for every open store, and for one a dead process left.
var slots = func() chan struct{} {
	if runtime.GOOS == "windows" {
		return make(chan struct{}, 2)
	}
	return make(chan struct{}, runtime.GOMAXPROCS(0))
}()

// skipUnderLoad leaves a scenario out with -short -race, where a login takes seconds and
// the other packages wait for the same few cores. Any other run makes it.
func skipUnderLoad(t *testing.T) {
	t.Helper()
	if testing.Short() && isSlow {
		t.Skip("-short -race only runs the change of the password")
	}
}

// takeSlot waits for a slot and keeps it until the files of the test are gone.
func takeSlot(t *testing.T) {
	t.Helper()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

// runOnNetwork runs a test in virtual time: a search for an account takes two minutes.
func runOnNetwork(t *testing.T, test func(t *testing.T, n *network)) {
	t.Helper()
	takeSlot(t)
	runInBubble(t, test)
}

func runInBubble(t *testing.T, test func(t *testing.T, n *network)) {
	t.Helper()
	startCompressor()
	n := &network{devices: map[string]*device{}, tasks: make(chan func()), done: make(chan struct{})}
	defer close(n.tasks)
	go func() {
		for task := range n.tasks {
			task()
			n.done <- struct{}{}
		}
	}()
	synctest.Test(t, func(t *testing.T) { test(t, n) })
}

// runOutside is for what starts a goroutine that never ends, which a bubble forbids.
func (n *network) runOutside(task func()) {
	n.tasks <- task
	<-n.done
}

func (n *network) attach(nodeId string, d *device) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.devices[nodeId] = d
}

func (n *network) detach(nodeId string) {
	n.mx.Lock()
	defer n.mx.Unlock()
	delete(n.devices, nodeId)
}

func (n *network) find(nodeId string) *device {
	n.mx.RLock()
	defer n.mx.RUnlock()
	return n.devices[nodeId]
}

// store is the disk of a device. The fault and crash tests stand in front of it.
type store interface {
	database.AuthStorer
	Delete(key local_store.DatabaseKey) error
	SetWithTTL(key local_store.DatabaseKey, value []byte, ttl time.Duration) error
	GetExpiration(key local_store.DatabaseKey) (uint64, error)
	NewReadTxn() (local_store.WarpTransactioner, error)
}

// device is one run of a node: a real store on disk, the real auth service and
// the handlers a recovery goes through. Only libp2p is left out.
type device struct {
	network *network
	disk    *local_store.DB
	nodeId  string
	ownerId string // the node keeps the one it started with
	stopApp context.CancelFunc

	auth     *auth.AuthService
	repo     *database.AuthRepo
	users    *database.UserRepo
	tweets   *database.TweetRepo
	media    *database.MediaRepo
	follows  *database.FollowRepo
	handlers map[stream.WarpRoute]warpnet.WarpHandlerFunc
}

// startDevice runs the node over the store in dir, as a start of the app does.
func startDevice(t *testing.T, n *network, dir string) *device {
	t.Helper()
	return startDeviceOn(t, n, dir, func(disk *local_store.DB) store { return disk })
}

func startDeviceOn(t *testing.T, n *network, dir string, wrap func(*local_store.DB) store) *device {
	t.Helper()
	disk, err := local_store.New(dir, local_store.DefaultOptions())
	require.NoError(t, err)
	db := wrap(disk)
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan domain.AuthNodeInfo)
	d := &device{
		network: n,
		disk:    disk,
		stopApp: cancel,
		repo:    database.NewAuthRepo(db, networkName),
		users:   database.NewUserRepo(db, networkName),
		tweets:  database.NewTweetRepo(db, nil),
		media:   database.NewMediaRepo(db),
		follows: database.NewFollowRepo(db),
	}
	d.auth = auth.NewAuthService(ctx, d.repo, d.users, ready)

	var restorer *restore.Restorer
	n.runOutside(func() { // its cache cleans itself up forever
		restorer = restore.NewRestorer(d.repo, d.users, d.tweets, d.media, d.follows, d)
	})
	d.handlers = map[stream.WarpRoute]warpnet.WarpHandlerFunc{
		event.PUBLIC_GET_INFO:               handler.StreamGetInfoHandler(d, nil),
		event.PUBLIC_GET_USER:               handler.StreamGetUserHandler(d.tweets, d.follows, d.users, d.repo, d),
		event.PUBLIC_GET_USERS_SEARCH:       handler.StreamSearchUsersHandler(d.users, ratelimit.NewSemaphore(2)),
		event.PUBLIC_GET_TWEETS:             handler.StreamGetTweetsHandler(d.tweets, d.users, d, d.media, d.repo),
		event.PUBLIC_GET_IMAGE:              handler.StreamGetImageHandler(d, d.media, d.users, d.media),
		event.PUBLIC_POST_IS_FOLLOWING:      handler.StreamIsFollowingHandler(d.follows, d.repo),
		event.PUBLIC_POST_IS_FOLLOWER:       handler.StreamIsFollowerHandler(d.follows, d.repo),
		event.PRIVATE_POST_USER:             handler.StreamUpdateProfileHandler(d.repo, d.users),
		event.PRIVATE_POST_RESTORE:          handler.StreamRestoreHandler(d.repo, restorer),
		event.PRIVATE_GET_SETTINGS_RECOVERY: handler.StreamGetRecoveryPhraseHandler(d.repo),
	}
	go d.serveLogins(ctx, ready)
	t.Cleanup(d.shutdown)
	return d
}

// serveLogins brings the node up on the key a login left, as app.go does.
func (d *device) serveLogins(ctx context.Context, ready chan domain.AuthNodeInfo) {
	for {
		select {
		case <-ctx.Done():
			return
		case info := <-ready:
			nodeIds, err := identity.ListNodeIds(d.repo.PrivateKey())
			if err != nil {
				return
			}
			d.nodeId, d.ownerId = nodeIds[0], cmp.Or(info.UserId, nodeIds[0])
			d.network.attach(d.nodeId, d)
			info.ID = d.nodeId
			select {
			case <-ctx.Done():
				return
			case ready <- info:
			}
		}
	}
}

// shutdown ends the run: the same device starts again with startDevice.
func (d *device) shutdown() {
	d.network.detach(d.nodeId)
	d.stopApp()
	d.disk.Close()
}

// login sends what the login form sends.
func (d *device) login(ev event.LoginEvent) (event.LoginResponse, error) {
	return d.auth.AuthLogin(ev, security.PSK{})
}

func (d *device) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: warpnet.FromStringToPeerID(d.nodeId), OwnerId: d.ownerId}
}

// GenericStream sends a request to another device the way a node does: both ways
// go through JSON.
func (d *device) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	receiver := d.network.find(nodeId)
	if receiver == nil {
		return nil, warpnet.ErrNodeIsOffline
	}
	resp, err := receiver.serve(d.nodeId, path, data)
	if err != nil {
		return json.Marshal(event.ResponseError{Code: http.StatusInternalServerError, Message: err.Error()})
	}
	return resp, nil
}

// call sends a request to the device's own node, as its frontend does.
func (d *device) call(path stream.WarpRoute, request, response any) error {
	data, err := d.serve(d.nodeId, path, request)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, response)
}

// serve answers with an error when a handler panics, as the node does.
func (d *device) serve(senderNodeId string, path stream.WarpRoute, data any) (_ []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	reader, writer := stream.NewLoopbackStream(
		warpnet.FromStringToPeerID(d.nodeId), warpnet.FromStringToPeerID(senderNodeId), path.ProtocolID(),
	)
	defer func() {
		_ = reader.Close()
		_ = writer.Close()
	}()
	resp, err := d.handlers[path](body, writer)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

// discover takes another device's owner from its node, as the discovery service
// does when it finds a peer.
func (d *device) discover(peer *device) error {
	ownerId := peer.NodeInfo().OwnerId
	if ownerId == d.NodeInfo().OwnerId {
		return nil
	}
	data, err := d.GenericStream(peer.nodeId, event.PUBLIC_GET_USER, event.GetUserEvent{UserId: ownerId})
	if err != nil {
		return err
	}
	var user domain.User
	if err := json.Unmarshal(data, &user); err != nil {
		return err
	}
	user.NodeId, user.IsOffline = peer.nodeId, false

	_, err = d.users.Create(user)
	isKnown := errors.Is(err, database.ErrUserAlreadyExists)
	if err != nil && !isKnown {
		return err
	}
	if _, err = identity.NewIdentity(d.users).UpdateNodeId(user); err != nil {
		return err
	}
	if isKnown {
		_, err = d.users.Update(user.Id, user)
	}
	return err
}

func meet(t *testing.T, a, b *device) {
	t.Helper()
	require.NoError(t, a.discover(b))
	require.NoError(t, b.discover(a))
}
