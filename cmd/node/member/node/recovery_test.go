//nolint:all
package node

import (
	"context"
	"crypto/ed25519"
	"net"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/cmd/node/member/auth"
	"github.com/Warp-net/warpnet/config"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/database"
	local_store "github.com/Warp-net/warpnet/database/local-store"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const (
	recoveryNetwork  = "testnet"
	discoveryTimeout = 2 * time.Minute
)

// liveApp is the member app without its window: a login raises a live node over the
// store, a logout stops it and closes the store.
type liveApp struct {
	db   *local_store.DB
	repo *database.AuthRepo
	auth *auth.AuthService
	node *MemberNode
}

func startLiveApp(t *testing.T, bootstrap ...string) *liveApp {
	t.Helper()
	db, err := local_store.New(t.TempDir(), local_store.DefaultOptions().WithSmallFiles())
	require.NoError(t, err)
	psk, err := security.GeneratePSK(recoveryNetwork, config.Config().Version)
	require.NoError(t, err)
	bootstrapNodes, err := warpnet.AddrInfosFromStrings(bootstrap)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan domain.AuthNodeInfo)
	a := &liveApp{db: db, repo: database.NewAuthRepo(db, recoveryNetwork)}
	a.auth = auth.NewAuthService(ctx, a.repo, database.NewUserRepo(db, recoveryNetwork), ready)
	settings := domain.NetworkSettings{HostV4: "127.0.0.1", HostV6: "::1", Port: findFreePort(t)}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case info := <-ready:
				if err := a.startNode(ctx, psk, settings, bootstrapNodes); err != nil {
					t.Errorf("start node: %v", err)
					return
				}
				nodeInfo := a.node.NodeInfo()
				info.ID, info.Addresses = nodeInfo.ID.String(), nodeInfo.Addresses
				ready <- info
			}
		}
	}()
	t.Cleanup(func() {
		a.signOut()
		cancel()
	})
	return a
}

func (a *liveApp) startNode(
	ctx context.Context, psk security.PSK, settings domain.NetworkSettings, bootstrapNodes []warpnet.WarpAddrInfo,
) error {
	if err := database.NewSettingsRepo(a.db).SetNetworkSettings(settings); err != nil {
		return err
	}
	nodeId, err := warpnet.IDFromPublicKey(a.repo.PrivateKey().Public().(ed25519.PublicKey))
	if err != nil {
		return err
	}
	node, err := NewMemberNode(ctx, a.repo.PrivateKey(), psk, nodeId, a.repo, a.db, bootstrapNodes)
	if err != nil {
		return err
	}
	node.mdnsService = noopMDNS{}
	a.node = node
	return node.Start()
}

func (a *liveApp) signIn(t *testing.T, ev event.LoginEvent) event.LoginResponse {
	t.Helper()
	resp, err := a.auth.AuthLogin(ev, nil)
	require.NoError(t, err)
	return resp
}

func (a *liveApp) signOut() {
	if a.node != nil {
		a.node.Stop()
		a.node = nil
	}
	a.auth.AuthLogout()
	a.auth.Reset()
}

// request calls the app's own node as its frontend does.
func request[T any](t *testing.T, a *liveApp, path stream.WarpRoute, body any) (resp T) {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	nodeId := a.node.NodeInfo().ID
	msg := event.Message{
		Body: data, MessageId: uuid.NewString(), NodeId: nodeId.String(), Destination: string(path), Timestamp: time.Now().UTC(),
	}
	msg.Signature = security.Sign(a.auth.PrivateKey(), msg.SigningBytes())
	answer, err := a.node.SelfStream(nodeId, nodeId, path, msg)
	require.NoError(t, err, path)
	var failure event.ResponseError
	_ = json.Unmarshal(answer, &failure)
	require.Zero(t, failure.Code, "%s: %s", path, failure.Message)
	require.NoError(t, json.Unmarshal(answer, &resp), "%s: %s", path, answer)
	return resp
}

func findFreePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	return port
}

// requireKnownOn waits until the discovery of a finds the user on the node.
func requireKnownOn(t *testing.T, a *liveApp, userId, nodeId string) {
	t.Helper()
	users := database.NewUserRepo(a.db, recoveryNetwork)
	require.Eventually(t, func() bool {
		known, err := users.Get(userId)
		return err == nil && known.NodeId == nodeId && !known.IsFrozen
	}, discoveryTimeout, 200*time.Millisecond, "the peer never saw the user on its node")
}

// requireSeenTweet opens the user's profile on a until the tweet comes.
func requireSeenTweet(t *testing.T, a *liveApp, userId, tweetId, signerNodeId string) {
	t.Helper()
	tweets := database.NewTweetRepo(a.db, nil)
	require.Eventually(t, func() bool {
		request[event.TweetsResponse](t, a, event.PUBLIC_GET_TWEETS, event.GetAllTweetsEvent{UserId: userId})
		tweet, err := tweets.Get(userId, tweetId)
		return err == nil && tweet.SignedRecord != nil && tweet.SignedRecord.NodeId == signerNodeId
	}, discoveryTimeout, time.Second, "the peer never got the tweet signed")
}

// TestAnAccountSurvivesOverRealNodes takes an account through a changed password,
// a recovered one and a lost device, with a friend on another node over libp2p.
func TestAnAccountSurvivesOverRealNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs live nodes, and a search for an account takes two minutes")
	}
	friend := startLiveApp(t)
	friendLogin := friend.signIn(t, event.LoginEvent{Username: "bob", Password: "Copper-Island-24-Vivid"})
	require.NotEmpty(t, friendLogin.Addresses)
	friendAddress := friendLogin.Addresses[0] + "/p2p/" + friendLogin.ID

	// by the login and password, or by the phrase under new ones
	cases := map[string]struct {
		login  string
		secret func(login, password, phrase string) event.LoginEvent
	}{
		"device replaced by the login and password": {"alice", func(login, password, _ string) event.LoginEvent {
			return event.LoginEvent{Username: login, Password: password, IsRestore: true}
		}},
		"device replaced by the phrase": {"erin", func(login, _, phrase string) event.LoginEvent {
			return event.LoginEvent{Username: login + "-new", Password: "Ember-Violin-42-Slice", RecoveryPhrase: phrase}
		}},
	}
	t.Run("accounts", func(t *testing.T) {
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				a := startLiveApp(t, friendAddress)
				signUp := a.signIn(t, event.LoginEvent{Username: tc.login, Password: "Olive-Tunnel-83-Fabric", IsRecoverable: true})
				userId := signUp.UserId
				wallet := a.repo.GetFirstNodePrivateKey()
				requireKnownOn(t, friend, userId, signUp.ID)
				requireKnownOn(t, a, friendLogin.UserId, friendLogin.ID)
				tweet := request[domain.Tweet](t, a, event.PRIVATE_POST_TWEET, domain.Tweet{UserId: userId, Text: "I was here"})
				for app, follow := range map[*liveApp]event.NewFollowEvent{
					a:      {FollowerId: userId, FollowingId: friendLogin.UserId},
					friend: {FollowerId: friendLogin.UserId, FollowingId: userId},
				} {
					request[any](t, app, event.PUBLIC_POST_FOLLOW, follow)
				}
				require.Eventually(t, func() bool {
					return database.NewFollowRepo(friend.db).IsFollowing(userId, friendLogin.UserId)
				}, discoveryTimeout, 100*time.Millisecond, "the friend never heard of its follower")
				a.signOut()

				changed := a.signIn(t, event.LoginEvent{
					Username: tc.login, Password: "Olive-Tunnel-83-Fabric",
					NewLogin: tc.login + "-2", NewPassword: "Nylon-Rocket-19-Winter",
				})
				require.Equal(t, userId, changed.UserId)
				require.NotEqual(t, signUp.ID, changed.ID)
				requireKnownOn(t, friend, userId, changed.ID)
				shown := request[event.RecoveryPhraseResponse](t, a, event.PRIVATE_GET_SETTINGS_RECOVERY, event.GetRecoveryPhraseEvent{
					Login: tc.login + "-2", Password: "Nylon-Rocket-19-Winter",
				})
				a.signOut()

				login, password := tc.login+"-3", "Dove-Kitchen-57-Rapid"
				recovered := a.signIn(t, event.LoginEvent{Username: login, Password: password, RecoveryPhrase: shown.Phrase})
				require.Equal(t, userId, recovered.UserId)
				require.NotEqual(t, changed.ID, recovered.ID)
				requireKnownOn(t, friend, userId, recovered.ID)
				require.Equal(t, wallet, a.repo.GetFirstNodePrivateKey())
				requireSeenTweet(t, friend, userId, tweet.Id, recovered.ID)
				a.signOut() // and the device is lost

				restoreBy := tc.secret(login, password, recovered.RecoveryPhrase)
				a = startLiveApp(t, friendAddress)
				restoring := a.signIn(t, restoreBy)
				require.Empty(t, restoring.UserId)
				requireKnownOn(t, a, friendLogin.UserId, friendLogin.ID)
				found := request[event.RestoreResponse](t, a, event.PRIVATE_POST_RESTORE, event.RestoreEvent{})
				require.Len(t, found.Candidates, 1)
				require.Equal(t, userId, found.Candidates[0].User.Id)
				require.True(t, found.Candidates[0].IsSigned)
				restored := request[event.RestoreResponse](t, a, event.PRIVATE_POST_RESTORE, event.RestoreEvent{UserId: userId})
				require.Equal(t, 1, restored.TweetsCount)
				require.Equal(t, 1, restored.FollowersCount)
				require.Len(t, restored.Followings, 1)
				a.signOut()

				relogged := a.signIn(t, event.LoginEvent{Username: restoreBy.Username, Password: restoreBy.Password})
				require.Equal(t, userId, relogged.UserId)
				requireKnownOn(t, a, userId, relogged.ID)
				requireKnownOn(t, friend, userId, relogged.ID)
				_, err := database.NewTweetRepo(a.db, nil).Get(userId, tweet.Id)
				require.NoError(t, err)
			})
		}
	})
}

// TestACutChangeIsFinishedOverRealNodes stops a change of the password on either side of
// the new encryption of the store, and lets the next login tell a live peer.
func TestACutChangeIsFinishedOverRealNodes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs live nodes")
	}
	const oldPassword, newPassword = "Olive-Tunnel-83-Fabric", "Nylon-Rocket-19-Winter"
	friend := startLiveApp(t)
	friendLogin := friend.signIn(t, event.LoginEvent{Username: "bob", Password: "Copper-Island-24-Vivid"})
	require.NotEmpty(t, friendLogin.Addresses)
	a := startLiveApp(t, friendLogin.Addresses[0]+"/p2p/"+friendLogin.ID)
	signUp := a.signIn(t, event.LoginEvent{Username: "alice", Password: oldPassword})
	requireKnownOn(t, friend, signUp.UserId, signUp.ID)
	wallet := a.repo.GetFirstNodePrivateKey()
	oldStoreKey, err := security.DeriveDatabaseKey("alice", oldPassword)
	require.NoError(t, err)
	newStoreKey, err := security.DeriveDatabaseKey("carol", newPassword)
	require.NoError(t, err)
	a.signOut()

	require.NoError(t, a.db.ChangeEncryptionKey(oldStoreKey, newStoreKey), "the app dies right after it")
	finished := a.signIn(t, event.LoginEvent{Username: "carol", Password: newPassword})
	require.Equal(t, signUp.UserId, finished.UserId)
	require.NotEqual(t, signUp.ID, finished.ID)
	requireKnownOn(t, friend, signUp.UserId, finished.ID)
	a.signOut()

	// version 0.8.166 changed the key first: the old pair still opened the store then
	require.NoError(t, a.db.ChangeEncryptionKey(newStoreKey, oldStoreKey))
	for range 2 {
		freed := a.signIn(t, event.LoginEvent{Username: "alice", Password: oldPassword})
		require.Equal(t, signUp.UserId, freed.UserId)
		require.Equal(t, signUp.ID, freed.ID)
		requireKnownOn(t, friend, signUp.UserId, signUp.ID)
		require.Equal(t, wallet, a.repo.GetFirstNodePrivateKey())
		a.signOut()
	}
}
