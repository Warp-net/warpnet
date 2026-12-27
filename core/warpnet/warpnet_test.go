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
package warpnet

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	p2pCrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const knownPeerID = "12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j"

// doubleEncodedPeerID is a paired device as a v0.8 node put it on the wire:
// the peer id text base58-encoded a second time, taken from a node log.
const doubleEncodedPeerID = "CovLVG4fQcqQqkmbD2mETbwwXsgJLFKafSwpsRDdiwiWzfRaxRboq3J4o45SDjA7zeTqhYb"

func TestWarpError_IsComparable(t *testing.T) {
	const sentinel WarpError = "boom"

	assert.Equal(t, "boom", sentinel.Error())
	assert.True(t, errors.Is(sentinel, sentinel))

	wrapped := errors.Join(errors.New("context"), sentinel)
	assert.True(t, errors.Is(wrapped, sentinel), "sentinels must survive wrapping")
}

func TestWarpStreamHandler_IsValid(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/public/get/user/0.0.0", true},
		{"/private/post/tweet/0.0.0", true},
		{"/internal/delete/tweet/0.0.0", true},
		{"public/get/user", false},    // no leading slash
		{"/public/patch/user", false}, // unknown verb
		{"/unknown/get/user", false},  // unknown scope
		{"/", false},                  // no verb, no scope
		{"", false},                   // empty
		{"/get/user", false},          // verb but no scope
		{"/public/user", false},       // scope but no verb
	}

	for _, c := range cases {
		wh := &WarpStreamHandler{Path: WarpProtocolID(c.path)}
		assert.Equalf(t, c.want, wh.IsValid(), "path %q", c.path)
	}
}

func TestWarpStreamHandler_StringNamesThePath(t *testing.T) {
	wh := &WarpStreamHandler{
		Path:    WarpProtocolID("/public/get/user/0.0.0"),
		Handler: func([]byte, WarpStream) (any, error) { return nil, nil },
	}
	assert.Contains(t, wh.String(), "/public/get/user/0.0.0")
}

func TestNodeInfo_RoleDetection(t *testing.T) {
	assert.True(t, NodeInfo{Type: RelayNode}.IsRelay())
	assert.True(t, NodeInfo{OwnerId: RelayNode}.IsRelay(), "pre-Type relays marked the role in OwnerId")
	assert.True(t, NodeInfo{OwnerId: "bootstrap"}.IsRelay(), "oldest relays used OwnerId 'bootstrap'")

	assert.False(t, NodeInfo{}.IsRelay())
	assert.False(t, NodeInfo{OwnerId: "some-user-id"}.IsRelay())

	assert.True(t, NodeInfo{Type: ModeratorNode}.IsModerator())
	assert.False(t, NodeInfo{}.IsModerator())
	assert.False(t, NodeInfo{Type: RelayNode}.IsModerator())
}

func TestNodeInfo_AliasesSurviveAnUnparseableEntry(t *testing.T) {
	// A device this node cannot address is worth less than the peer itself:
	// failing the whole info cost the peer its place in discovery.
	var info NodeInfo
	err := json.Unmarshal(
		[]byte(`{"owner_id":"owner-1","node_id":"`+knownPeerID+`",`+
			`"aliases":["`+doubleEncodedPeerID+`","`+knownPeerID+`"]}`),
		&info,
	)

	require.NoError(t, err)
	assert.Equal(t, "owner-1", info.OwnerId)
	assert.Equal(t, FromStringToPeerID(knownPeerID), info.ID)
	assert.Equal(t, AliasIDs{FromStringToPeerID(knownPeerID)}, info.Aliases)
}

func TestAliasIDs_UnmarshalDropsWhatItCannotAddress(t *testing.T) {
	known := FromStringToPeerID(knownPeerID)

	for _, c := range []struct {
		name string
		raw  string
		want AliasIDs
	}{
		{"a paired device", `["` + knownPeerID + `"]`, AliasIDs{known}},
		{"the same device twice", `["` + knownPeerID + `","` + knownPeerID + `"]`, AliasIDs{known, known}},
		{"a double-encoded device", `["` + doubleEncodedPeerID + `"]`, nil},
		{"garbage", `["","not-a-peer-id","12D3KooW","../../etc/passwd"]`, nil},
		{"no devices", `[]`, nil},
		{"no list at all", `null`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ids AliasIDs
			require.NoError(t, json.Unmarshal([]byte(c.raw), &ids))
			assert.Equal(t, c.want, ids)
		})
	}

	t.Run("a list of something else is still an error", func(t *testing.T) {
		for _, raw := range []string{`"` + knownPeerID + `"`, `{"id":"` + knownPeerID + `"}`, `[1,2]`, `[`} {
			var ids AliasIDs
			assert.Errorf(t, json.Unmarshal([]byte(raw), &ids), "%s must not decode", raw)
		}
	})
}

func TestAliasIDs_MarshalWritesThePeerIDText(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	second, err := IDFromPublicKey(pub)
	require.NoError(t, err)

	ids := AliasIDs{FromStringToPeerID(knownPeerID), second}

	data, err := json.Marshal(ids)
	require.NoError(t, err)
	assert.JSONEq(t, `["`+knownPeerID+`","`+second.String()+`"]`, string(data),
		"an alias goes on the wire as its peer id text, encoded exactly once")

	var decoded AliasIDs
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, ids, decoded)
}

func TestFromStringToPeerID_RejectsGarbageWithoutPanicking(t *testing.T) {
	valid := FromStringToPeerID(knownPeerID)
	assert.Equal(t, knownPeerID, valid.String())

	for _, bad := range []string{
		"",
		"not-a-peer-id",
		"12D3KooW",
		strings.Repeat("Q", 300),
		"../../etc/passwd",
		"12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j-tampered",
	} {
		assert.Emptyf(t, string(FromStringToPeerID(bad)), "%q must not decode", bad)
	}
}

func TestFromBytesToPeerID_RejectsGarbage(t *testing.T) {
	assert.Empty(t, string(FromBytesToPeerID(nil)))
	assert.Empty(t, string(FromBytesToPeerID([]byte("junk"))))
}

func TestPeerIDPublicKeyRoundTrip(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	id, err := IDFromPublicKey(pub)
	require.NoError(t, err)
	assert.NotEmpty(t, string(id))

	back := FromIDToPubKey(id)
	assert.Equal(t, ed25519.PublicKey(back), pub, "the id must yield the exact same key")

	pk, err := UnmarshalEd25519PublicKey(pub)
	require.NoError(t, err)
	assert.NotNil(t, pk)
}

func TestIDFromPublicKey_RejectsWrongSizedKeys(t *testing.T) {
	for _, size := range []int{0, 1, 16, 31, 33, 64} {
		_, err := IDFromPublicKey(make([]byte, size))
		assert.Errorf(t, err, "a %d-byte key is not ed25519", size)
	}
}

func TestFromIDToPubKey_UnknownIDYieldsEmpty(t *testing.T) {
	assert.Empty(t, FromIDToPubKey(""), "an empty id has no key to extract")
}

func TestUnmarshalEd25519PublicKey_RejectsGarbage(t *testing.T) {
	_, err := UnmarshalEd25519PublicKey(nil)
	assert.Error(t, err)
	_, err = UnmarshalEd25519PublicKey([]byte("too short"))
	assert.Error(t, err)
}

func TestNewMultiaddr(t *testing.T) {
	a, err := NewMultiaddr("/ip4/1.2.3.4/tcp/4001")
	require.NoError(t, err)
	assert.Equal(t, "/ip4/1.2.3.4/tcp/4001", a.String())

	for _, bad := range []string{"", "not-an-address", "/ip4/999.999.999.999/tcp/4001", "/tcp"} {
		_, err := NewMultiaddr(bad)
		assert.Errorf(t, err, "%q must be rejected", bad)
	}
}

func TestIsPublicMultiAddress(t *testing.T) {
	public := []string{
		"/ip4/8.8.8.8/tcp/4001",
		"/ip4/207.154.221.44/tcp/4001",
		"/ip6/2606:4700:4700::1111/tcp/4001",
	}
	for _, s := range public {
		a, err := NewMultiaddr(s)
		require.NoError(t, err)
		assert.Truef(t, IsPublicMultiAddress(a), "%s should be public", s)
	}

	private := []string{
		"/ip4/127.0.0.1/tcp/4001",
		"/ip4/0.0.0.0/tcp/4001",
		"/ip4/10.0.0.5/tcp/4001",
		"/ip4/192.168.1.10/tcp/4001",
		"/ip4/172.16.0.1/tcp/4001",
		"/ip4/169.254.1.1/tcp/4001",
		"/ip4/224.0.0.1/tcp/4001",
		"/ip6/::1/tcp/4001",
	}
	for _, s := range private {
		a, err := NewMultiaddr(s)
		require.NoError(t, err)
		assert.Falsef(t, IsPublicMultiAddress(a), "%s must not be announced as public", s)
	}

	dns, err := NewMultiaddr("/dns4/example.com/tcp/4001")
	require.NoError(t, err)
	assert.False(t, IsPublicMultiAddress(dns))
}

func TestRelayAddressDetection(t *testing.T) {
	assert.True(t, IsRelayAddress("/ip4/1.2.3.4/tcp/4001/p2p-circuit/p2p/"+knownPeerID))
	assert.False(t, IsRelayAddress("/ip4/1.2.3.4/tcp/4001"))
	assert.False(t, IsRelayAddress(""))

	circuit, err := NewMultiaddr("/ip4/1.2.3.4/tcp/4001/p2p/" + knownPeerID + "/p2p-circuit")
	require.NoError(t, err)
	assert.True(t, IsRelayMultiaddress(circuit))

	direct, err := NewMultiaddr("/ip4/1.2.3.4/tcp/4001")
	require.NoError(t, err)
	assert.False(t, IsRelayMultiaddress(direct))
}

func TestIsNoAddressesError(t *testing.T) {
	assert.True(t, IsNoAddressesError(routing.ErrNotFound))
	assert.True(t, IsNoAddressesError(errors.Join(errors.New("dial"), routing.ErrNotFound)))
	assert.False(t, IsNoAddressesError(nil))
	assert.False(t, IsNoAddressesError(errors.New("connection refused")))
}

func TestAddrInfoParsing(t *testing.T) {
	full := "/ip4/1.2.3.4/tcp/4001/p2p/" + knownPeerID

	info, err := AddrInfoFromString(full)
	require.NoError(t, err)
	assert.Equal(t, knownPeerID, info.ID.String())
	require.Len(t, info.Addrs, 1)

	maddr, err := NewMultiaddr(full)
	require.NoError(t, err)
	info2, err := AddrInfoFromP2pAddr(maddr)
	require.NoError(t, err)
	assert.Equal(t, info.ID, info2.ID)

	_, err = AddrInfoFromString("/ip4/1.2.3.4/tcp/4001")
	assert.Error(t, err)

	_, err = AddrInfoFromString("garbage")
	assert.Error(t, err)
}

func TestAddrInfosFromStringsMergesOnePeer(t *testing.T) {
	other := "12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU"
	infos, err := AddrInfosFromStrings([]string{
		"/ip4/1.2.3.4/tcp/4001/p2p/" + knownPeerID,
		"/ip4/1.2.3.4/tcp/4002/p2p/" + other,
		"/ip6/2001:db8::1/tcp/4001/p2p/" + knownPeerID,
	})
	require.NoError(t, err)
	require.Len(t, infos, 2)
	assert.Equal(t, knownPeerID, infos[0].ID.String())
	assert.Equal(t, other, infos[1].ID.String())
	require.Len(t, infos[0].Addrs, 2)
	assert.Equal(t, "/ip6/2001:db8::1/tcp/4001", infos[0].Addrs[1].String())

	_, err = AddrInfosFromStrings([]string{"/ip4/1.2.3.4/tcp/4001"})
	assert.Error(t, err)
}

func TestHostStatsAreAlwaysPopulated(t *testing.T) {
	assert.NotPanics(t, func() {
		mem := GetMemoryStats()
		assert.NotNil(t, mem)

		cpu := GetCPUStats()
		assert.NotNil(t, cpu)

		_, _ = GetNetworkIO()
		_ = GetMacAddr()
	})
}

func signChain(t *testing.T, userId string, keys ...ed25519.PrivateKey) []domain.NodeIdChange {
	t.Helper()
	var chain []domain.NodeIdChange
	for i := 1; i < len(keys); i++ {
		change, err := SignNodeIdChange(userId, chain, keys[i-1], keys[i])
		require.NoError(t, err)
		chain = append(chain, change)
	}
	return chain
}

func newNodeKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

func nodeIdOf(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	id, err := IDFromPublicKey(key.Public().(ed25519.PublicKey))
	require.NoError(t, err)
	return id.String()
}

func TestSignedNodeIdChangesVerify(t *testing.T) {
	keys := []ed25519.PrivateKey{newNodeKey(t), newNodeKey(t), newNodeKey(t)}
	chain := signChain(t, "user", keys...)
	require.NoError(t, VerifyNodeIdChanges(chain))
	for i, change := range chain {
		assert.Equal(t, nodeIdOf(t, keys[i]), change.From)
		assert.Equal(t, nodeIdOf(t, keys[i+1]), change.To)
		assert.Equal(t, uint64(i+1), change.Seq)
	}
	assert.Empty(t, chain[0].Prev)
	assert.Equal(t, chain[0].Hash(), chain[1].Prev)
	require.NoError(t, VerifyNodeIdChanges(nil))
}

func TestNodeIdChangesWithBadSignaturesAreRefused(t *testing.T) {
	k0, k1, k2, intruder := newNodeKey(t), newNodeKey(t), newNodeKey(t), newNodeKey(t)
	valid := signChain(t, "user", k0, k1, k2)
	firstId := FromStringToPeerID(valid[0].From)
	_, secpPub, err := p2pCrypto.GenerateSecp256k1Key(rand.Reader)
	require.NoError(t, err)
	secpId, err := peer.IDFromPublicKey(secpPub)
	require.NoError(t, err)

	mutations := map[string]func(c []domain.NodeIdChange) []domain.NodeIdChange{
		"another user":    func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].UserId = "mallory"; return c },
		"another from":    func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = nodeIdOf(t, intruder); return c },
		"another to":      func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].To = nodeIdOf(t, intruder); return c },
		"another seq":     func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].Seq = 7; return c },
		"another prev":    func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].Prev[0] ^= 1; return c },
		"from signature":  func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].FromSig[0] ^= 1; return c },
		"to signature":    func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].ToSig[0] ^= 1; return c },
		"no to signature": func(c []domain.NodeIdChange) []domain.NodeIdChange { c[1].ToSig = nil; return c },
		"the NodeId as a CID": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			c[0].From = peer.ToCid(firstId).String()
			return c
		},
		"not a NodeId":      func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = "node"; return c },
		"a non-ed25519 key": func(c []domain.NodeIdChange) []domain.NodeIdChange { c[0].From = secpId.String(); return c },
		"a nanosecond later": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			c[1].IssuedAt = c[1].IssuedAt.Add(time.Nanosecond)
			return c
		},
		"swapped signatures": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			c[0].FromSig, c[0].ToSig = c[0].ToSig, c[0].FromSig
			return c
		},
		"signed by an intruder": func(c []domain.NodeIdChange) []domain.NodeIdChange {
			forged, err := SignNodeIdChange("user", nil, intruder, k1)
			require.NoError(t, err)
			forged.From = c[0].From
			c[0] = forged
			return c
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			var copied []domain.NodeIdChange
			data, err := json.Marshal(valid)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(data, &copied))
			assert.ErrorIs(t, VerifyNodeIdChanges(mutate(copied)), ErrBadNodeIdChange)
		})
	}
	require.NoError(t, VerifyNodeIdChanges(valid), "the original stays valid")
}
