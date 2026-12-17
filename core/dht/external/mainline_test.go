// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"strings"
	"testing"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	"github.com/anacrolix/dht/v2/krpc"
	alog "github.com/anacrolix/log"
	"github.com/anacrolix/torrent/bencode"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func newLocalDHT(t *testing.T, size int) []string {
	t.Helper()
	servers := make([]*btdht.Server, 0, size)
	addrs := make([]string, 0, size)
	for range size {
		conn, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
		require.NoError(t, err)
		cfg := btdht.NewDefaultServerConfig()
		cfg.Conn = conn
		cfg.NoSecurity = true
		cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
		cfg.StartingNodes = func() ([]btdht.Addr, error) { return nil, nil }
		cfg.SendLimiter = rate.NewLimiter(rate.Inf, 0)
		s, err := btdht.NewServer(cfg)
		require.NoError(t, err)
		t.Cleanup(s.Close)
		servers = append(servers, s)
		addrs = append(addrs, conn.LocalAddr().String())
	}
	for _, s := range servers {
		for _, other := range servers {
			if s == other {
				continue
			}
			ua := other.Addr().(*net.UDPAddr)
			require.NoError(t, s.AddNode(krpc.NodeInfo{ID: other.ID(), Addr: krpc.NodeAddr{IP: ua.IP, Port: ua.Port}}))
		}
	}
	return addrs
}

func newClient(t *testing.T, bootstrap []string) *btdht.Server {
	t.Helper()
	conn, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)
	cfg := btdht.NewDefaultServerConfig()
	cfg.Conn = conn
	cfg.Passive = true
	cfg.NoSecurity = true
	cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
	cfg.StartingNodes = func() ([]btdht.Addr, error) { return btdht.ResolveHostPorts(bootstrap) }
	cfg.SendLimiter = rate.NewLimiter(rate.Inf, 0)
	s, err := btdht.NewServer(cfg)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	_, err = s.BootstrapContext(context.Background())
	require.NoError(t, err)
	return s
}

func newPeerKey(t *testing.T) (ed25519.PrivateKey, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return priv, pub
}

func TestNATPunchability(t *testing.T) {
	require.True(t, natPreserved.isPunchableWith(natRemapped))
	require.True(t, natUnknown.isPunchableWith(natPreserved))
	require.True(t, natSymmetric.isPunchableWith(natPublic))
	require.True(t, natPublic.isPunchableWith(natSymmetric))
	require.False(t, natSymmetric.isPunchableWith(natSymmetric))
	require.True(t, natSymmetric.isPunchableWith(natPreserved))
	require.True(t, natRemapped.isPunchableWith(natSymmetric))
}

func TestRecordSignVerify(t *testing.T) {
	priv, pub := newPeerKey(t)
	addr := "/ip4/11.0.0.11/tcp/4001"
	rec := newPeerRecord(pub, []string{addr}, natPreserved, time.Now()).sign(priv)

	require.NoError(t, rec.verify(time.Now()))
	require.Equal(t, Peer{Key: pub, Addrs: []string{addr}, IsPunchable: true}, rec.peer(natRemapped))
	require.True(t, rec.peer(natSymmetric).IsPunchable)
	symmetric := rec
	symmetric.NAT = natSymmetric
	require.False(t, symmetric.peer(natSymmetric).IsPunchable)

	tampered := rec
	tampered.Addrs = []string{"/ip4/6.6.6.6/tcp/4001"}
	require.ErrorIs(t, tampered.verify(time.Now()), errRecordSignature)

	require.ErrorIs(t, rec.verify(time.Now().Add(recordMaxAge+time.Minute)), errRecordExpired)

	otherPriv, _ := newPeerKey(t)
	require.ErrorIs(t, rec.sign(otherPriv).verify(time.Now()), errRecordSignature)

	rec.Key = rec.Key[:4]
	require.ErrorIs(t, rec.verify(time.Now()), errRecordKey)
}

func TestRecordFitsBEP44Limits(t *testing.T) {
	priv, pub := newPeerKey(t)
	addrs := make([]string, 0, maxRecordAddrs+3)
	for range maxRecordAddrs + 3 {
		addrs = append(addrs, "/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/65535")
	}
	rec := newPeerRecord(pub, addrs, natSymmetric, time.Now()).sign(priv)
	require.Len(t, rec.Addrs, maxRecordAddrs)
	require.LessOrEqual(t, len(bencode.MustMarshal(rec)), 1000)

	m := NewMainline(context.Background(), priv, Network(strings.Repeat("long-private-network-name", 8)))
	require.LessOrEqual(t, len(m.knockSalt(pub, knockSlots-1)), 64)
	require.LessOrEqual(t, len(m.boardSalt(time.Now().Unix()/3600, boardSlots-1)), 64)
	require.LessOrEqual(t, len(m.addrSalt()), 64)
}

func TestBoardKeyIsSharedByNetworkAndMajorVersion(t *testing.T) {
	priv, _ := newPeerKey(t)
	a := NewMainline(context.Background(), priv, Network("testnet"))
	b := NewMainline(context.Background(), priv, Network("testnet"))
	c := NewMainline(context.Background(), priv, Network("warpnet"))
	require.Equal(t, a.boardKey, b.boardKey)
	require.NotEqual(t, a.boardKey, c.boardKey)
}

func TestPutTraverseGetFrom(t *testing.T) {
	bootstrap := newLocalDHT(t, 6)
	writer := newClient(t, bootstrap)
	reader := newClient(t, bootstrap)

	priv, key := newPeerKey(t)
	pub := publicKeyBytes(key)
	salt := []byte("warpnet/testnet/addr")
	ctx := context.Background()

	rec := newPeerRecord(key, nil, natPreserved, time.Now()).sign(priv)
	require.NoError(t, put(ctx, writer, priv, salt, rec, time.Hour))

	var found traversalResult
	require.Eventually(t, func() bool {
		found = traverse(ctx, reader, pub, salt)
		return found.value != nil
	}, 10*time.Second, 100*time.Millisecond, "the reader finds the stored value")
	require.NotEmpty(t, found.closest)
	require.NoError(t, found.value.records[0].verify(time.Now()))
	require.Equal(t, key, ed25519.PublicKey(found.value.records[0].Key))

	direct, ok := getFrom(ctx, reader, found.closest, pub, salt, nil)
	require.True(t, ok)
	require.Equal(t, found.value.seq, direct.seq)

	_, ok = getFrom(ctx, reader, found.closest, pub, salt, &direct.seq)
	require.False(t, ok, "nodes answer without a value when nothing is newer than seq")

	rec.NAT = natSymmetric
	rec = rec.sign(priv)
	require.NoError(t, put(ctx, writer, priv, salt, rec, time.Hour))
	newer, ok := getFrom(ctx, reader, found.closest, pub, salt, &direct.seq)
	require.True(t, ok)
	require.Greater(t, newer.seq, direct.seq)
	require.Len(t, newer.records, 1, "a record replaces the older one of the same peer")
	require.Equal(t, natSymmetric, newer.records[0].NAT)

	_, ok = getFrom(ctx, reader, found.closest, pub, []byte("warpnet/testnet/other"), nil)
	require.False(t, ok)
}

func TestDetectExternalAddrOnLoopback(t *testing.T) {
	bootstrap := newLocalDHT(t, 4)
	client := newClient(t, bootstrap)

	ext, err := detectExternalAddr(context.Background(), client, client.Addr().(*net.UDPAddr).Port)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", ext.ip.String())
	require.Equal(t, natPublic, ext.nat)
}

func TestDetectExternalAddrNeedsVotes(t *testing.T) {
	bootstrap := newLocalDHT(t, 1)
	client := newClient(t, bootstrap)
	ext, err := detectExternalAddr(context.Background(), client, 1)
	require.ErrorIs(t, err, errNotEnoughVotes)
	require.Equal(t, natUnknown, ext.nat)
}

func TestPutMergesRecordsOfDifferentPeers(t *testing.T) {
	bootstrap := newLocalDHT(t, 6)
	writer := newClient(t, bootstrap)
	shared, _ := newPeerKey(t)
	pub := publicKeyBytes(shared.Public().(ed25519.PublicKey))
	salt := []byte("warpnet/testnet/knock/x/0")
	ctx := context.Background()

	keys := make([]ed25519.PublicKey, 0, 3)
	for range 3 {
		priv, key := newPeerKey(t)
		rec := newPeerRecord(key, nil, natPreserved, time.Now())
		require.NoError(t, put(ctx, writer, shared, salt, rec.sign(priv), time.Minute))
		keys = append(keys, key)
	}

	found := traverse(ctx, writer, pub, salt)
	require.NotNil(t, found.value)
	got := make([]ed25519.PublicKey, 0, len(found.value.records))
	for _, rec := range found.value.records {
		require.NoError(t, rec.verify(time.Now()))
		got = append(got, rec.Key)
	}
	require.ElementsMatch(t, keys, got)
}

func TestMergeRecordsDropsExpiredAndKeepsSize(t *testing.T) {
	now := time.Now()
	prev := &storedRecord{seq: now.UnixMilli() + 10}
	for i := range 10 {
		priv, key := newPeerKey(t)
		rec := newPeerRecord(key, nil, natPreserved, now.Add(-time.Duration(i)*time.Second))
		prev.records = append(prev.records, rec.sign(priv))
	}
	stale, staleKey := newPeerKey(t)
	prev.records = append(prev.records, newPeerRecord(staleKey, nil, natPreserved, now.Add(-time.Hour)).sign(stale))

	priv, key := newPeerKey(t)
	rec := newPeerRecord(key, nil, natPreserved, now).sign(priv)
	merged, err := mergeRecords(prev, rec, time.Minute)
	require.NoError(t, err)
	require.Greater(t, merged.seq, prev.seq)
	require.True(t, hasRecord(merged.records, rec))
	require.LessOrEqual(t, len(bencode.MustMarshal(merged.records)), maxValueSize)
	require.Greater(t, len(merged.records), 1)
	for _, r := range merged.records {
		require.NotEqual(t, string(staleKey), string(r.Key))
	}
	for i := 1; i < len(merged.records)-1; i++ {
		require.GreaterOrEqual(t, merged.records[i].Time, merged.records[i+1].Time)
	}
}
