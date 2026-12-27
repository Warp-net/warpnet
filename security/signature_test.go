package security

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignAndVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	assert.NoError(t, err)

	body := []byte("message to sign")
	sig := Sign(priv, body)
	assert.NotEmpty(t, sig)

	err = VerifySignature(pub, body, sig)
	assert.NoError(t, err)
}

func TestVerifySignature_WrongBody(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)

	sig := Sign(priv, []byte("original message"))
	err := VerifySignature(pub, []byte("tampered message"), sig)
	assert.True(t, errors.Is(err, ErrSignatureVerificationFailed))
}

func TestVerifySignature_InvalidBase64(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	err := VerifySignature(pub, []byte("body"), "not-valid-base64!!!")
	assert.Error(t, err)
}

func TestSign_Deterministic(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(nil)
	body := []byte("same message")

	s1 := Sign(priv, body)
	s2 := Sign(priv, body)
	assert.Equal(t, s1, s2)
}

func TestVerifySignature_WrongKey(t *testing.T) {
	_, priv1, _ := ed25519.GenerateKey(nil)
	pub2, _, _ := ed25519.GenerateKey(nil)

	body := []byte("message")
	sig := Sign(priv1, body)

	err := VerifySignature(pub2, body, sig)
	assert.True(t, errors.Is(err, ErrSignatureVerificationFailed))
}

func TestBuildNodeIdInlinesTheKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	nodeId, err := BuildNodeId(pub)
	require.NoError(t, err)
	again, err := BuildNodeId(pub)
	require.NoError(t, err)
	assert.Equal(t, nodeId, again)
	assert.True(t, strings.HasPrefix(nodeId, "12D3KooW"), nodeId)

	_, err = BuildNodeId(pub[:16])
	assert.Error(t, err)
}

func TestVerifyNodeIdSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	nodeId, err := BuildNodeId(pub)
	require.NoError(t, err)
	body := []byte("warpnet/node-id-change/v1")
	sig := ed25519.Sign(priv, body)
	require.NoError(t, VerifyNodeIdSignature(nodeId, body, sig))

	otherPub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	otherNodeId, err := BuildNodeId(otherPub)
	require.NoError(t, err)
	id, err := peer.Decode(nodeId)
	require.NoError(t, err)
	_, secpPub, err := crypto.GenerateSecp256k1Key(rand.Reader)
	require.NoError(t, err)
	secpId, err := peer.IDFromPublicKey(secpPub)
	require.NoError(t, err)

	refused := map[string]struct {
		nodeId string
		body   []byte
	}{
		"a tampered body":     {nodeId, []byte("warpnet/node-id-change/v2")},
		"another node":        {otherNodeId, body},
		"the NodeId as a CID": {peer.ToCid(id).String(), body},
		"not a NodeId":        {"node", body},
		"a non-ed25519 key":   {secpId.String(), body},
	}
	for name, c := range refused {
		t.Run(name, func(t *testing.T) {
			err := VerifyNodeIdSignature(c.nodeId, c.body, sig)
			assert.True(t, errors.Is(err, ErrSignatureVerificationFailed), "%v", err)
		})
	}
}
