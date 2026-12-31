//nolint:all
package identity

import (
	"testing"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/require"
)

func TestASignedRecordIsItsAuthorsOnly(t *testing.T) {
	key, stranger := newNodeKey(t), newNodeKey(t)
	nodeIds := []string{nodeIdOf(t, key)}
	tweet := domain.Tweet{Id: "t1", UserId: "user", Text: "one", CreatedAt: time.Now(), ImageKeys: []string{"a"}, Username: "alice", Pinned: true, Moderation: &domain.TweetModeration{}}
	signed, err := NewSigner(key).SignTweet(tweet)
	require.NoError(t, err)

	data, err := json.Marshal(domain.Tweet{SignedRecord: signed, Text: "a peer's own words"})
	require.NoError(t, err)
	var kept domain.Tweet
	require.NoError(t, json.Unmarshal(data, &kept))
	verified, err := NewVerifier(nodeIds...).VerifyTweet(kept.SignedRecord)
	require.NoError(t, err, "a peer's store and wire keep the signed text as it is")
	require.Equal(t, "one", verified.Text)
	require.Equal(t, []string{"a"}, verified.ImageKeys)
	require.Empty(t, verified.Username)
	require.False(t, verified.Pinned)
	require.Nil(t, verified.Moderation)

	for name, change := range map[string]func(r *domain.SignedRecord){
		"the text":       func(r *domain.SignedRecord) { r.Body = `{"id":"t1","user_id":"user","text":"forged"}` },
		"the signature":  func(r *domain.SignedRecord) { r.Sig = append([]byte{r.Sig[0] ^ 1}, r.Sig[1:]...) },
		"no signature":   func(r *domain.SignedRecord) { r.Sig = nil },
		"another signer": func(r *domain.SignedRecord) { r.NodeId = nodeIdOf(t, stranger) },
		"no signer":      func(r *domain.SignedRecord) { r.NodeId = "" },
	} {
		forged := *signed
		change(&forged)
		_, err = NewVerifier(nodeIds...).VerifyTweet(&forged)
		require.ErrorIs(t, err, ErrBadSignedRecord, name)
		_, err = NewVerifier(append(nodeIds, nodeIdOf(t, stranger), "", "not a NodeId")...).VerifyTweet(&forged)
		require.ErrorIs(t, err, ErrBadSignedRecord, name)
	}
	_, err = NewVerifier(nodeIds...).VerifyTweet(nil)
	require.ErrorIs(t, err, ErrBadSignedRecord)
	_, err = NewVerifier(nodeIds...).VerifyProfile(signed)
	require.ErrorIs(t, err, ErrBadSignedRecord, "one kind of record never passes for another")
}

func TestASponsoredTweetIsSignedAsOthersSeeIt(t *testing.T) {
	key := newNodeKey(t)
	signed, err := NewSigner(key).SignTweet(domain.Tweet{Id: "t1", UserId: "user", Text: "secret", ImageKeys: []string{"secret"}, Price: &domain.Price{}})
	require.NoError(t, err)
	require.NotContains(t, signed.Body, "secret")
}

func TestOneSignedProfileOutweighsAnyNumberOfLiars(t *testing.T) {
	key := newNodeKey(t)
	nodeId := nodeIdOf(t, key)
	older, newer, future := time.Now().Add(-time.Hour), time.Now(), time.Now().Add(1000*time.Hour)
	sign := func(name string, at *time.Time) *domain.SignedRecord {
		signed, err := NewSigner(key).SignProfile(domain.User{Id: "user", Username: name, UpdatedAt: at})
		require.NoError(t, err)
		return signed
	}

	var copies []domain.User
	for range 20 {
		copies = append(copies, domain.User{Id: "attackers-choice", NodeId: nodeId, Username: "alice", UpdatedAt: &future})
		copies = append(copies, domain.User{Id: "user", NodeId: nodeId, Username: "send USDT", UpdatedAt: &future, SignedRecord: sign("old alice", &older)})
	}
	copies = append(copies,
		domain.User{Id: "user", NodeId: nodeId, Username: "merged by a peer", SignedRecord: sign("alice", &newer)},
		domain.User{Id: "attackers-choice", NodeId: nodeId, SignedRecord: sign("alice", &newer)},
	)

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{nodeIdOf(t, newNodeKey(t)), nodeId}, copies)
	require.NoError(t, err)
	require.Len(t, candidates, 1, "our signature names one user")
	require.Equal(t, "user", candidates[0].User.Id)
	require.Equal(t, "alice", candidates[0].User.Username, "the newest signed profile, whoever keeps it")
	require.True(t, candidates[0].IsSigned)
	require.True(t, candidates[0].IsProfileSigned)
	require.Nil(t, candidates[0].User.SignedRecord, "the owner's own node signs anew")
}

func TestASignedProfileNamesTheNodeIdToo(t *testing.T) {
	v1, v2 := newNodeKey(t), newNodeKey(t)
	signed, err := NewSigner(v1).SignProfile(domain.User{Id: "user"})
	require.NoError(t, err)
	candidates, err := NewIdentity(nil).ListRestoreCandidates(
		[]string{nodeIdOf(t, v1), nodeIdOf(t, v2)},
		[]domain.User{{Id: "user", NodeId: nodeIdOf(t, v2)}, {Id: "user", NodeId: nodeIdOf(t, v2), SignedRecord: signed}},
	)
	require.NoError(t, err)
	require.Equal(t, nodeIdOf(t, v1), candidates[0].User.NodeId)
}

func TestAStolenOldKeyDoesNotRewriteTheProfile(t *testing.T) {
	k0, k1 := newNodeKey(t), newNodeKey(t)
	n1 := nodeIdOf(t, k1)
	past, now := time.Now().Add(-time.Hour), time.Now()
	owners, err := NewSigner(k1).SignProfile(domain.User{Id: "user", Username: "alice", UpdatedAt: &past})
	require.NoError(t, err)
	thiefs, err := NewSigner(k0).SignProfile(domain.User{Id: "user", Username: "thief", UpdatedAt: &now})
	require.NoError(t, err)
	chain := signChain(t, k0, k1)

	candidates, err := NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{
		{Id: "user", NodeId: n1, NodeIdChanges: chain, SignedRecord: thiefs},
		{Id: "user", NodeId: n1, NodeIdChanges: chain, SignedRecord: owners},
	})
	require.NoError(t, err)
	require.Equal(t, "alice", candidates[0].User.Username)

	candidates, err = NewIdentity(nil).ListRestoreCandidates([]string{n1}, []domain.User{{Id: "user", NodeId: n1, NodeIdChanges: chain, Username: "alice"}})
	require.NoError(t, err)
	require.True(t, candidates[0].IsSigned)
	require.False(t, candidates[0].IsProfileSigned, "the account is ours, the profile is the peers' word")
}
