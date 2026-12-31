//nolint:all
package handler

import (
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

// rotatedUser runs a real change of login and password for userId and signs
// the NodeId change with both keys, as the auth service does after it.
func rotatedUser(t *testing.T, userId, login string) (before, after domain.User) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	auth := database.NewAuthRepo(db, "testnet")
	require.NoError(t, auth.Authenticate(login, "Old1234$"))
	_, err = auth.SetOwner(domain.Owner{UserId: userId, Login: login})
	require.NoError(t, err)
	oldKey := auth.PrivateKey()
	from, err := warpnet.IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	require.NoError(t, err)
	auth.Logout()

	moved := database.NewAuthRepo(db, "testnet")
	require.NoError(t, moved.ChangePassword(login, "Old1234$", login+"-moved", "New1234$"))
	to, err := warpnet.IDFromPublicKey(moved.PrivateKey().Public().(ed25519.PublicKey))
	require.NoError(t, err)
	chain, err := identity.Chain(nil).Extend(userId, nil, oldKey, moved.PrivateKey())
	require.NoError(t, err)
	return domain.User{Id: userId, NodeId: from.String(), Username: "alice"},
		domain.User{Id: userId, NodeId: to.String(), Username: "alice", NodeIdChanges: chain}
}

func newMemoryUserRepo(t *testing.T) *database.UserRepo {
	t.Helper()
	db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
	require.NoError(t, err)
	require.NoError(t, db.Run(make([]byte, 32)))
	t.Cleanup(db.Close)
	return database.NewUserRepo(db, "testnet")
}

func TestStoreUsersFollowsANodeIdChangeFromAThirdPartyCopy(t *testing.T) {
	before, after := rotatedUser(t, "alice-id", "alice")
	users := newMemoryUserRepo(t)
	_, err := users.Create(before)
	require.NoError(t, err)

	stale := after
	stale.Username = "rolled back by a stale copy"
	storeUsers(users, []domain.User{stale}, "some-other-node", warpnet.NodeInfo{})

	got, err := users.Get("alice-id")
	require.NoError(t, err)
	require.Equal(t, after.NodeId, got.NodeId, "a verified chain changes the NodeId even from a copy")
	require.Equal(t, "alice", got.Username, "a copy changes the node and the chain, nothing else")
}

func TestStoreUsersTakesTheNodeIdChangeKeyOnlyFromTheUsersNode(t *testing.T) {
	user, _ := rotatedUser(t, "alice-id", "alice")
	users := newMemoryUserRepo(t)

	forged := user
	forged.NodeIdChangeKey = []byte("a stranger's key")
	storeUsers(users, []domain.User{forged}, "some-other-node", warpnet.NodeInfo{})
	got, err := users.Get("alice-id")
	require.NoError(t, err)
	require.Empty(t, got.NodeIdChangeKey)

	own := user
	own.NodeIdChangeKey = []byte("alice's key")
	storeUsers(users, []domain.User{own}, user.NodeId, warpnet.NodeInfo{})
	storeUsers(users, []domain.User{forged}, "some-other-node", warpnet.NodeInfo{})
	got, err = users.Get("alice-id")
	require.NoError(t, err)
	require.Equal(t, own.NodeIdChangeKey, got.NodeIdChangeKey)
}

func TestStoreUsersIgnoresAForgedChainInACopy(t *testing.T) {
	before, _ := rotatedUser(t, "alice-id", "alice")
	_, forged := rotatedUser(t, "alice-id", "mallory") // the same user id, the intruder's own nodes
	users := newMemoryUserRepo(t)
	_, err := users.Create(before)
	require.NoError(t, err)

	storeUsers(users, []domain.User{forged}, "some-other-node", warpnet.NodeInfo{})

	got, err := users.Get("alice-id")
	require.NoError(t, err)
	require.Equal(t, before.NodeId, got.NodeId)
}

func TestStoreUsersNeverBindsANodeIdFromAThirdPartyCopy(t *testing.T) {
	users := newMemoryUserRepo(t)
	_, err := users.Create(domain.User{Id: "alice-id", Username: "alice"})
	require.NoError(t, err)

	storeUsers(users, []domain.User{{Id: "alice-id", NodeId: "evil-node"}}, "some-other-node", warpnet.NodeInfo{})

	got, err := users.Get("alice-id")
	require.NoError(t, err)
	require.Empty(t, got.NodeId, "only the user's own node or a signed chain gives it a NodeId")
}

func TestStoreUsersKeepsTheChainOfAUserItMeetsAfterTheChange(t *testing.T) {
	_, after := rotatedUser(t, "alice-id", "alice")
	users := newMemoryUserRepo(t)

	storeUsers(users, []domain.User{after}, after.NodeId, warpnet.NodeInfo{})

	got, err := users.Get("alice-id")
	require.NoError(t, err)
	require.Equal(t, after.NodeId, got.NodeId)
	require.Len(t, got.NodeIdChanges, 1, "a user met after the change keeps its old NodeIds")
}

func TestAProfileRefreshTakesTheNodeIdChangeKeyFromTheUsersOwnNode(t *testing.T) {
	ownKey, ownNodeId := newRestoreKey(t)
	ownerNewKey, ownerNewNodeId := newRestoreKey(t)
	thiefKey, thiefNodeId := newRestoreKey(t)
	nodeIdChangeKey, _ := newRestoreKey(t)
	thiefNodeIdChangeKey, _ := newRestoreKey(t)

	users := newMemoryUserRepo(t)
	known := domain.User{Id: "alice-id", Username: "alice", NodeId: ownNodeId}
	_, err := users.Create(known)
	require.NoError(t, err)

	answer := known
	answer.NodeIdChangeKey = nodeIdChangeKey.Public().(ed25519.PublicKey)
	streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		return json.Marshal(answer)
	}}
	h := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, users, stubAuth{owner: domain.Owner{UserId: "me", NodeId: "my-node"}}, streamer)
	_, err = h(marshal(t, event.GetUserEvent{UserId: "alice-id"}), nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		stored, err := users.Get("alice-id")
		return err == nil && len(stored.NodeIdChangeKey) > 0
	}, 5*time.Second, 10*time.Millisecond)

	change := func(changeKey, newKey ed25519.PrivateKey, newNodeId string) domain.User {
		chain, err := identity.Chain(nil).Extend("alice-id", changeKey, ownKey, newKey)
		require.NoError(t, err)
		return domain.User{Id: "alice-id", NodeId: newNodeId, NodeIdChanges: chain}
	}
	userIdentity := identity.NewIdentity(users)
	stolen, err := userIdentity.UpdateNodeId(change(thiefNodeIdChangeKey, thiefKey, thiefNodeId))
	require.NoError(t, err)
	require.Equal(t, thiefNodeId, stolen.NodeId)
	rescued, err := userIdentity.UpdateNodeId(change(nodeIdChangeKey, ownerNewKey, ownerNewNodeId))
	require.NoError(t, err, "the key learned before the theft proves the owner")
	require.Equal(t, ownerNewNodeId, rescued.NodeId)
	require.False(t, rescued.IsFrozen)
}

func TestAFirstMeetingTakesTheNodeIdChangeKeyOnlyFromTheUsersOwnNode(t *testing.T) {
	const ownNodeId, strangerNodeId = "alices-node", "strangers-node"
	key := []byte("NodeId change key")
	answer := domain.User{Id: "alice-id", Username: "alice", NodeId: ownNodeId, NodeIdChangeKey: key}
	streamer := stubUserStreamer{genericStreamFn: func(string, stream.WarpRoute, any) ([]byte, error) {
		return json.Marshal(answer)
	}}
	for askedNodeId, want := range map[string][]byte{ownNodeId: key, strangerNodeId: nil} {
		users := newMemoryUserRepo(t)
		h := StreamGetUserHandler(stubUserTweetsCounter{}, stubUserFollowsCounter{}, users, stubAuth{owner: domain.Owner{UserId: "me", NodeId: "my-node"}}, streamer)
		_, err := h(marshal(t, event.GetUserEvent{UserId: "alice-id", NodeId: askedNodeId}), nil)
		require.NoError(t, err)
		stored, err := users.Get("alice-id")
		require.NoError(t, err)
		require.Equal(t, want, stored.NodeIdChangeKey, askedNodeId)

		users = newMemoryUserRepo(t)
		storeUsers(users, []domain.User{answer}, askedNodeId, stubStreamer{}.NodeInfo())
		stored, err = users.Get("alice-id")
		require.NoError(t, err)
		require.Equal(t, want, stored.NodeIdChangeKey, "in a list of users from "+askedNodeId)
	}
}
