//nolint:all
package moderator

import (
	"context"
	"crypto/ed25519"
	"github.com/Warp-net/warpnet/core/rating"
	"sync"
	"testing"
	"time"

	memberpubsub "github.com/Warp-net/warpnet/cmd/node/member/pubsub"
	modpubsub "github.com/Warp-net/warpnet/cmd/node/moderator/pubsub"
	"github.com/Warp-net/warpnet/cmd/node/moderator/round"
	"github.com/Warp-net/warpnet/cmd/node/moderator/vote"
	"github.com/Warp-net/warpnet/core/identity"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/require"
)

// troikaConnector backs both the Moderator and its pubsub with one real
// libp2p host. Streams stay canned: PUBLIC_GET_TWEET serves the offending
// tweet, PUBLIC_POST_MODERATION_RESULT records the reporter delivery.
type troikaConnector struct {
	host    warpnet.P2PNode
	ownerId string
	tweet   domain.Tweet

	mu          sync.Mutex
	deliveries  []event.ModerationVerdictEvent
	deliveredTo []string
}

func (c *troikaConnector) Node() warpnet.P2PNode  { return c.host }
func (c *troikaConnector) ID() warpnet.WarpPeerID { return c.host.ID() }
func (c *troikaConnector) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{ID: c.host.ID(), OwnerId: c.ownerId}
}
func (c *troikaConnector) SelfStream(warpnet.WarpPeerID, warpnet.WarpPeerID, stream.WarpRoute, any) ([]byte, error) {
	return nil, nil
}
func (c *troikaConnector) GenericStream(nodeIdStr string, path stream.WarpRoute, data any) ([]byte, error) {
	switch path {
	case event.PUBLIC_GET_TWEET:
		return json.Marshal(c.tweet)
	case event.PUBLIC_POST_MODERATION_RESULT:
		if r, ok := data.(event.ModerationVerdictEvent); ok {
			c.mu.Lock()
			c.deliveries = append(c.deliveries, r)
			c.deliveredTo = append(c.deliveredTo, nodeIdStr)
			c.mu.Unlock()
		}
		return []byte(event.Accepted), nil
	}
	return []byte(event.Accepted), nil
}

func (c *troikaConnector) takeDeliveries() ([]event.ModerationVerdictEvent, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]event.ModerationVerdictEvent(nil), c.deliveries...),
		append([]string(nil), c.deliveredTo...)
}

func newTroikaHost(t *testing.T) warpnet.P2PNode {
	t.Helper()
	h, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func hostPrivKey(t *testing.T, h warpnet.P2PNode) ed25519.PrivateKey {
	t.Helper()
	sk := h.Peerstore().PrivKey(h.ID())
	require.NotNil(t, sk)
	raw, err := sk.Raw()
	require.NoError(t, err)
	require.Len(t, raw, ed25519.PrivateKeySize, "libp2p host identity must be ed25519")
	return ed25519.PrivateKey(raw)
}

// TestTroikaIntegration runs the full protocol over an actual gossipsub
// network: a member publishes a report, three moderators vote on the real votes
// topic, the deterministic chair aggregates and delivers a signed verdict to
// the reporter exactly once, and its Final clears the round on every moderator.
//
// Meanwhile an ordinary member node broadcasts a signed Final of its own. A
// Final is honored only from a peer that voted in the round, so the stranger
// neither silences the report nor relabels the audit reference.
func TestTroikaIntegration(t *testing.T) {
	// Every moderator's model condemns the tweet: the honest outcome is FAIL.
	withEngine(t, fixedEngine{ok: false, reason: "Hate"})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	const window = 6 * time.Second

	_, offenderNodeId := targetNodeKey()
	offender := domain.User{Id: "offender", NodeId: offenderNodeId}
	tweet := signTweet(t, domain.Tweet{Id: "tweet-1", Text: "hello world", UserId: offender.Id})

	moderators := make([]*Moderator, 0, 3)
	connectors := make([]*troikaConnector, 0, 3)
	hosts := make([]warpnet.P2PNode, 0, 5)
	for i := 0; i < 3; i++ {
		h := newTroikaHost(t)
		conn := &troikaConnector{host: h, tweet: tweet}
		ps := modpubsub.NewPubSub(ctx, rating.NewPeersRatings())
		require.NoError(t, ps.Run(conn))
		t.Cleanup(func() { _ = ps.Close() })

		m, err := NewModerator(ctx, conn, ps, ps, ps, hostPrivKey(t, h))
		require.NoError(t, err)
		// No volunteer suppression or takeover: all three vote at once and
		// the deterministic chair carries the decision at the window close.
		m.rounds = round.NewRegistry(m.selfID(), m, round.Schedule{
			Window: window, Failover: time.Hour, Step: time.Hour,
		})
		require.NoError(t, m.Start())
		t.Cleanup(m.Close)

		moderators = append(moderators, m)
		connectors = append(connectors, conn)
		hosts = append(hosts, h)
	}

	reporterHost := newTroikaHost(t)
	hosts = append(hosts, reporterHost)
	reporterPS, err := memberpubsub.NewPubSub(ctx, rating.NewPeersRatings(), nil, "", nil, nil)
	require.NoError(t, err)
	reporterPS.Run(&troikaConnector{host: reporterHost, ownerId: "reporter-owner"})
	t.Cleanup(func() { _ = reporterPS.Close() })
	require.NoError(t, reporterPS.Gossip().SubscribeRaw(event.ReportsTopic, func([]byte) error { return nil }))

	// The attacker is an ordinary member node: no engine, no vote, no role.
	// It only listens to the two moderation topics to learn the round id.
	attackerHost := newTroikaHost(t)
	hosts = append(hosts, attackerHost)
	attackerPS, err := memberpubsub.NewPubSub(ctx, rating.NewPeersRatings(), nil, "", nil, nil)
	require.NoError(t, err)
	attackerPS.Run(&troikaConnector{host: attackerHost, ownerId: "attacker-owner"})
	t.Cleanup(func() { _ = attackerPS.Close() })

	var (
		mu       sync.Mutex
		reportID string
		voters   = map[domain.ID]struct{}{}
	)
	require.NoError(t, attackerPS.Gossip().SubscribeRaw(event.ReportsTopic, func(data []byte) error {
		var msg event.Message
		var rep event.ReportEvent
		if json.Unmarshal(data, &msg) != nil || json.Unmarshal(msg.Body, &rep) != nil {
			return nil
		}
		mu.Lock()
		reportID = rep.ReportID()
		mu.Unlock()
		return nil
	}))
	require.NoError(t, attackerPS.Gossip().SubscribeRaw(vote.Topic, func(data []byte) error {
		var msg event.Message
		var v vote.Event
		if json.Unmarshal(data, &msg) != nil || json.Unmarshal(msg.Body, &v) != nil || v.Final {
			return nil
		}
		mu.Lock()
		voters[msg.NodeId] = struct{}{}
		mu.Unlock()
		return nil
	}))

	for i, a := range hosts {
		for _, b := range hosts[i+1:] {
			require.NoError(t, a.Connect(ctx, peer.AddrInfo{ID: b.ID(), Addrs: b.Addrs()}))
		}
	}
	require.Eventually(t, func() bool {
		return len(reporterPS.Gossip().Subscribers(event.ReportsTopic)) >= 3 &&
			len(attackerPS.Gossip().Subscribers(event.ReportsTopic)) >= 3 &&
			len(attackerPS.Gossip().Subscribers(vote.Topic)) >= 3
	}, 20*time.Second, 50*time.Millisecond, "moderators never joined the moderation topics")
	time.Sleep(2 * time.Second) // subscriptions are announced before the heartbeats that graft the mesh

	require.NoError(t, reporterPS.PublishReport(event.ReportEvent{
		Type:         domain.ModerationTweetType,
		TargetUserID: "offender",
		TargetNodeID: offender.NodeId,
		ObjectID:     func() *domain.ID { id := domain.ID("tweet-1"); return &id }(),
		Reason:       "Hate",
	}))
	opened := time.Now()

	// Wait until the attacker has seen the report and all three votes, so
	// the rounds are open and fully voted when the forged Final lands.
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return reportID != "" && len(voters) == 3
	}, window/2, 100*time.Millisecond, "the attacker never saw the report and all three votes")

	// A Final the attacker was never entitled to, with the verdict reversed.
	mu.Lock()
	id := reportID
	mu.Unlock()
	body, err := json.Marshal(vote.Event{ReportID: id, Final: true, Result: domain.OK})
	require.NoError(t, err)
	require.NoError(t, attackerPS.Gossip().Publish(event.Message{Body: body}, vote.Topic))

	// The forged Final does not silence the open rounds.
	time.Sleep(time.Second)
	require.Less(t, time.Since(opened), window, "sanity: the window must still be open here")
	for _, m := range moderators {
		require.Equal(t, 1, m.rounds.Len(), "a non-voter's Final must not close the round")
	}

	// The deterministic chair still carries the honest verdict, exactly once.
	countDeliveries := func() (total int, got event.ModerationVerdictEvent, to string) {
		for _, c := range connectors {
			ds, tos := c.takeDeliveries()
			total += len(ds)
			if len(ds) > 0 {
				got, to = ds[0], tos[0]
			}
		}
		return total, got, to
	}
	require.Eventually(t, func() bool {
		n, _, _ := countDeliveries()
		return n >= 1
	}, 20*time.Second, 50*time.Millisecond, "the chair never delivered the verdict")
	time.Sleep(time.Second) // a second finalizer would surface here
	total, got, deliveredTo := countDeliveries()
	require.Equal(t, 1, total, "exactly one moderator delivers the verdict")
	require.Equal(t, domain.FAIL, got.Verdict, "the quorum's FAIL stands; the forged OK was ignored")
	require.Equal(t, reporterHost.ID().String(), deliveredTo, "the verdict must go to the reporter's node")
	require.Equal(t, reporterPS.OwnerID(), got.ReporterID, "the reporter identity must be the one the member node stamped")
	require.Len(t, got.Votes, 3, "all three moderators must have voted")
	require.NoError(t, got.VerifyQuorum(), "members must be able to recount the verdict")
	judgedTweet, err := identity.NewVerifier(offender.NodeId).VerifyTweet(got.SignedRecord)
	require.NoError(t, err, "members must see that the author wrote it")
	require.Equal(t, "hello world", judgedTweet.Text)

	// The signature must verify against the pubkey recovered from the
	// chair's peer id — the exact check member nodes run.
	chairPeer := warpnet.FromStringToPeerID(got.ModeratorID)
	require.NotEmpty(t, chairPeer)
	pubKey := warpnet.FromIDToPubKey(chairPeer)
	require.NotEmpty(t, pubKey)
	require.NoError(t, got.Verify(pubKey))

	// Every moderator files the quorum's real verdict, not the stranger's.
	for _, m := range moderators {
		safe, unsafe := m.corpus.Len()
		require.Equal(t, 0, safe, "the forged OK must never become a reference")
		require.Equal(t, 1, unsafe, "the quorum's FAIL is the only reference")
	}

	// The chair's own Final clears the rounds everywhere.
	require.Eventually(t, func() bool {
		for _, m := range moderators {
			if m.rounds.Len() != 0 {
				return false
			}
		}
		return true
	}, 10*time.Second, 200*time.Millisecond, "the chair's Final must clear every round")
}
