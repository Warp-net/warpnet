//nolint:all
package restore

import (
	"crypto/ed25519"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type fakeOwnerRepo struct {
	owner        domain.User
	knownNodeIds map[string]bool
}

func (r fakeOwnerRepo) Get(string) (domain.User, error) { return r.owner, nil }
func (r fakeOwnerRepo) GetByNodeID(nodeId string) (domain.User, error) {
	if r.knownNodeIds[nodeId] {
		return domain.User{Id: "friend", NodeId: nodeId}, nil
	}
	return domain.User{}, errors.New("user not found")
}
func (r fakeOwnerRepo) UpdateNodeId(string, string, domain.User) (domain.User, error) {
	return domain.User{}, errors.New("the owner's record must stay")
}

type fakeNetwork struct {
	mx        sync.Mutex
	peerIds   []warpnet.WarpPeerID
	users     map[string]domain.User
	askedNode map[string]int
}

func (n *fakeNetwork) connect(peerId warpnet.WarpPeerID) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.peerIds = append(n.peerIds, peerId)
}

func (n *fakeNetwork) Peers() []warpnet.WarpPeerID {
	n.mx.Lock()
	defer n.mx.Unlock()
	return slices.Clone(n.peerIds)
}

func (n *fakeNetwork) GenericStream(nodeId string, path stream.WarpRoute, _ any) ([]byte, error) {
	n.mx.Lock()
	defer n.mx.Unlock()
	n.askedNode[nodeId]++
	user, ok := n.users[nodeId]
	if !ok || path != event.PUBLIC_GET_USER {
		return nil, errors.New("no answer")
	}
	return json.Marshal(user)
}

type fakeNotifier struct {
	mx           sync.Mutex
	failuresLeft int
	added        []domain.Notification
}

func (n *fakeNotifier) count() int {
	n.mx.Lock()
	defer n.mx.Unlock()
	return len(n.added)
}

func (n *fakeNotifier) Add(notification domain.Notification) error {
	n.mx.Lock()
	defer n.mx.Unlock()
	if n.failuresLeft > 0 {
		n.failuresLeft--
		return errors.New("disk full")
	}
	n.added = append(n.added, notification)
	return nil
}

func newNode(t *testing.T) (ed25519.PrivateKey, warpnet.WarpPeerID) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	peerId, err := warpnet.IDFromPublicKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, err)
	return key, peerId
}

func ownerOnNodes(t *testing.T, keys ...ed25519.PrivateKey) domain.User {
	t.Helper()
	chain, err := identity.Chain(nil).Extend("owner", nil, keys...)
	require.NoError(t, err)
	return domain.User{Id: "owner", NodeIdChanges: chain}
}

func TestTheOwnerLearnsOnceThatAnotherDeviceRestoredTheAccount(t *testing.T) {
	ownKey, ownPeerId := newNode(t)
	thiefKey, thiefPeerId := newNode(t)
	strangerKey, liarPeerId := newNode(t)
	_, friendPeerId := newNode(t)
	_, relayPeerId := newNode(t)

	for name, tt := range map[string]struct {
		claimed      domain.User
		failuresLeft int
		wantNotified int
	}{
		"a restore":                       {claimed: ownerOnNodes(t, ownKey, thiefKey), wantNotified: 1},
		"a restore, the first note fails": {claimed: ownerOnNodes(t, ownKey, thiefKey), failuresLeft: 1, wantNotified: 1},
		"a claim with no signature":       {claimed: domain.User{Id: "owner"}},
		"a chain our key never signed":    {claimed: ownerOnNodes(t, strangerKey, thiefKey)},
	} {
		t.Run(name, func(t *testing.T) {
			network := &fakeNetwork{
				peerIds: []warpnet.WarpPeerID{friendPeerId, relayPeerId, liarPeerId},
				users: map[string]domain.User{
					thiefPeerId.String(): tt.claimed,
					liarPeerId.String():  {Id: "owner"},
				},
				askedNode: map[string]int{},
			}
			repo := fakeOwnerRepo{
				owner:        domain.User{Id: "owner", NodeId: ownPeerId.String()},
				knownNodeIds: map[string]bool{friendPeerId.String(): true},
			}
			notifier := &fakeNotifier{failuresLeft: tt.failuresLeft}
			detector := NewForeignRestoreDetector("owner", repo, network, network, notifier)

			synctest.Test(t, func(t *testing.T) {
				detector.stop = make(chan struct{})
				detector.Start()
				time.Sleep(time.Minute)
				synctest.Wait()
				require.Zero(t, notifier.count())

				network.connect(thiefPeerId)
				metAt := time.Now()
				for notifier.count() < tt.wantNotified && time.Since(metAt) < time.Hour {
					time.Sleep(time.Second)
					synctest.Wait()
				}
				if tt.wantNotified > 0 {
					require.LessOrEqual(t, time.Since(metAt), 3*detectInterval, "the owner learns within seconds")
				}
				time.Sleep(10 * time.Minute)
				detector.Close()
			})

			require.Len(t, notifier.added, tt.wantNotified)
			if tt.wantNotified > 0 {
				require.Equal(t, domain.NotificationAccountRestoredType, notifier.added[0].Type)
				require.Equal(t, "owner", notifier.added[0].RecepientId)
			}
			require.Zero(t, network.askedNode[friendPeerId.String()], "a node of a known user is not asked")
		})
	}
}
