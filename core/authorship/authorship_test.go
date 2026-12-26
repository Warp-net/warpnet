//nolint:all
package authorship

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

type stubUserStore struct {
	getFn    func(userId string) (domain.User, error)
	createFn func(user domain.User) (domain.User, error)
	created  []domain.User
}

func (s *stubUserStore) Get(userId string) (domain.User, error) {
	if s.getFn != nil {
		return s.getFn(userId)
	}
	return domain.User{}, database.ErrUserNotFound
}

func (s *stubUserStore) Create(user domain.User) (domain.User, error) {
	s.created = append(s.created, user)
	if s.createFn != nil {
		return s.createFn(user)
	}
	return user, nil
}

type stubStreamer struct {
	fn func(nodeId string, path stream.WarpRoute, data any) ([]byte, error)
}

func (s stubStreamer) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	if s.fn != nil {
		return s.fn(nodeId, path, data)
	}
	return nil, nil
}

// peerStream mints a real peer id and a loopback stream whose remote peer is it.
func peerStream(t *testing.T) (warpnet.WarpPeerID, warpnet.WarpStream) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	_, server := stream.NewLoopbackStream(id, id, "/test/route/0.0.0")
	return id, server
}

func TestFetchActor(t *testing.T) {
	const actorId = "actor-1"
	nodeId, s := peerStream(t)

	t.Run("known actor is returned from storage", func(t *testing.T) {
		repo := &stubUserStore{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		actor, err := FetchActor(repo, stubStreamer{}, s, actorId)
		require.NoError(t, err)
		require.Equal(t, actorId, actor.Id)
		require.Empty(t, repo.created)
	})

	t.Run("a non-not-found lookup failure surfaces", func(t *testing.T) {
		lookupErr := errors.New("store down")
		repo := &stubUserStore{getFn: func(string) (domain.User, error) {
			return domain.User{}, lookupErr
		}}
		_, err := FetchActor(repo, stubStreamer{}, s, actorId)
		require.ErrorIs(t, err, lookupErr)
	})

	t.Run("no stream means no remote lookup", func(t *testing.T) {
		_, err := FetchActor(&stubUserStore{}, stubStreamer{}, nil, actorId)
		require.ErrorIs(t, err, database.ErrUserNotFound)
	})

	t.Run("stream failure surfaces", func(t *testing.T) {
		streamErr := errors.New("offline")
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return nil, streamErr
		}}
		_, err := FetchActor(&stubUserStore{}, streamer, s, actorId)
		require.ErrorIs(t, err, streamErr)
	})

	t.Run("garbage response surfaces", func(t *testing.T) {
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return []byte("{"), nil
		}}
		_, err := FetchActor(&stubUserStore{}, streamer, s, actorId)
		require.Error(t, err)
	})

	t.Run("an empty remote record is still not found", func(t *testing.T) {
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{})
		}}
		_, err := FetchActor(&stubUserStore{}, streamer, s, actorId)
		require.ErrorIs(t, err, database.ErrUserNotFound)
	})

	t.Run("a fetched actor is cached locally", func(t *testing.T) {
		repo := &stubUserStore{}
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: actorId, NodeId: nodeId.String()})
		}}
		actor, err := FetchActor(repo, streamer, s, actorId)
		require.NoError(t, err)
		require.Equal(t, actorId, actor.Id)
		require.Len(t, repo.created, 1)
	})

	t.Run("an already-existing cache entry is not an error", func(t *testing.T) {
		repo := &stubUserStore{createFn: func(domain.User) (domain.User, error) {
			return domain.User{}, database.ErrUserAlreadyExists
		}}
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: actorId, NodeId: nodeId.String()})
		}}
		_, err := FetchActor(repo, streamer, s, actorId)
		require.NoError(t, err)
	})

	t.Run("a failing cache write surfaces", func(t *testing.T) {
		createErr := errors.New("write down")
		repo := &stubUserStore{createFn: func(domain.User) (domain.User, error) {
			return domain.User{}, createErr
		}}
		streamer := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: actorId, NodeId: nodeId.String()})
		}}
		_, err := FetchActor(repo, streamer, s, actorId)
		require.ErrorIs(t, err, createErr)
	})
}

func TestVerifyActor(t *testing.T) {
	const actorId = "actor-1"
	nodeId, s := peerStream(t)

	t.Run("actor on the sending node is accepted", func(t *testing.T) {
		repo := &stubUserStore{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: nodeId.String()}, nil
		}}
		actor, err := VerifyActor(repo, stubStreamer{}, s, actorId)
		require.NoError(t, err)
		require.Equal(t, actorId, actor.Id)
	})

	t.Run("actor on another node is rejected", func(t *testing.T) {
		repo := &stubUserStore{getFn: func(id string) (domain.User, error) {
			return domain.User{Id: id, NodeId: "somebody-else"}, nil
		}}
		_, err := VerifyActor(repo, stubStreamer{}, s, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("an unresolvable actor is rejected", func(t *testing.T) {
		_, err := VerifyActor(&stubUserStore{}, stubStreamer{}, nil, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})
}

func (*stubUserStore) Update(string, domain.User) (domain.User, error) {
	return domain.User{}, errStubUpdate
}

// errStubUpdate refuses a NodeId change in user stubs: a test that needs one sets it up.
var errStubUpdate = errors.New("stub: user update not set up")

// movedAccount signs up actorId on a disk store and changes its pair once, so
// the real rotation changes its NodeId from the first one to the second.
func movedAccount(t *testing.T, actorId, login string) (from, to warpnet.WarpPeerID, chain []domain.NodeIdChange) {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions())
	require.NoError(t, err)
	t.Cleanup(db.Close)
	repo := database.NewAuthRepo(db, "testnet")
	require.NoError(t, repo.Authenticate(login, "Old1234$"))
	_, err = repo.SetOwner(domain.Owner{UserId: actorId, Login: login})
	require.NoError(t, err)
	from, err = warpnet.IDFromPublicKey(repo.PrivateKey().Public().(ed25519.PublicKey))
	require.NoError(t, err)
	repo.Logout()

	moved := database.NewAuthRepo(db, "testnet")
	require.NoError(t, moved.ChangePassword(login, "Old1234$", login+"-moved", "New1234$"))
	to, err = warpnet.IDFromPublicKey(moved.PrivateKey().Public().(ed25519.PublicKey))
	require.NoError(t, err)
	chain, err = moved.GetNodeIdChanges()
	require.NoError(t, err)
	return from, to, chain
}

func TestVerifyActorFollowsAVerifiedNodeIdChange(t *testing.T) {
	const actorId = "actor-1"
	from, to, chain := movedAccount(t, actorId, "alice")
	_, s := stream.NewLoopbackStream(to, to, "/test/route/0.0.0")

	newUsers := func(t *testing.T) *database.UserRepo {
		db, err := local_store.New("", local_store.DefaultOptions().WithInMemory(true))
		require.NoError(t, err)
		key := make([]byte, 32)
		require.NoError(t, db.Run(key))
		t.Cleanup(db.Close)
		users := database.NewUserRepo(db)
		_, err = users.Create(domain.User{Id: actorId, NodeId: from.String(), Username: "alice"})
		require.NoError(t, err)
		return users
	}
	answer := func(u domain.User) stubStreamer {
		return stubStreamer{fn: func(nodeId string, path stream.WarpRoute, _ any) ([]byte, error) {
			require.Equal(t, to.String(), nodeId, "the record is asked from the sender only")
			return json.Marshal(u)
		}}
	}

	t.Run("a post from the new NodeId changes the stored one once the chain verifies", func(t *testing.T) {
		users := newUsers(t)
		actor, err := VerifyActor(users, answer(domain.User{Id: actorId, NodeId: to.String(), NodeIdChanges: chain}), s, actorId)
		require.NoError(t, err)
		require.Equal(t, to.String(), actor.NodeId)
		stored, err := users.Get(actorId)
		require.NoError(t, err)
		require.Equal(t, to.String(), stored.NodeId)
		require.Equal(t, "alice", stored.Username, "only the node and the chain change")
	})

	t.Run("a sender with a chain of its own is refused", func(t *testing.T) {
		users := newUsers(t)
		_, intruder, foreign := movedAccount(t, actorId, "mallory") // the same user id, signed by its own nodes
		_, intruderStream := stream.NewLoopbackStream(intruder, intruder, "/test/route/0.0.0")
		forged := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) {
			return json.Marshal(domain.User{Id: actorId, NodeId: intruder.String(), NodeIdChanges: foreign})
		}}
		_, err := VerifyActor(users, forged, intruderStream, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
		stored, err := users.Get(actorId)
		require.NoError(t, err)
		require.Equal(t, from.String(), stored.NodeId)
	})

	t.Run("the owner of this node stays on it", func(t *testing.T) {
		users := newUsers(t)
		own, _ := stream.NewLoopbackStream(from, to, "/test/route/0.0.0") // this node is the one the owner left, by a stolen pair
		_, err := VerifyActor(users, answer(domain.User{Id: actorId, NodeId: to.String(), NodeIdChanges: chain}), own, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
		stored, err := users.Get(actorId)
		require.NoError(t, err)
		require.Equal(t, from.String(), stored.NodeId, "only this node's own login changes its owner's NodeId")
	})

	t.Run("a record that names another node is ignored", func(t *testing.T) {
		users := newUsers(t)
		_, err := VerifyActor(users, answer(domain.User{Id: actorId, NodeId: from.String(), NodeIdChanges: chain}), s, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("a record of another user is ignored", func(t *testing.T) {
		users := newUsers(t)
		_, err := VerifyActor(users, answer(domain.User{Id: "someone-else", NodeId: to.String(), NodeIdChanges: chain}), s, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})

	t.Run("a sender that does not answer changes nothing", func(t *testing.T) {
		users := newUsers(t)
		silent := stubStreamer{fn: func(string, stream.WarpRoute, any) ([]byte, error) { return nil, errors.New("offline") }}
		_, err := VerifyActor(users, silent, s, actorId)
		require.ErrorIs(t, err, warpnet.ErrForeignAuthor)
	})
}
