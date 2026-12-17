// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package dht

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Warp-net/warpnet/core/warpnet"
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

func newPeerKey(t *testing.T) (ed25519.PrivateKey, warpnet.WarpPeerID) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	id, err := warpnet.IDFromPublicKey(pub)
	require.NoError(t, err)
	return priv, id
}

func TestRecordSignVerify(t *testing.T) {
	priv, id := newPeerKey(t)
	addr, err := warpnet.NewMultiaddr("/ip4/11.0.0.11/tcp/4001")
	require.NoError(t, err)
	rec := newPeerRecord(id, []warpnet.WarpAddress{addr}, natPreserved, time.Now())
	rec = rec.sign(priv)

	got, err := rec.verify(time.Now())
	require.NoError(t, err)
	require.Equal(t, id, got)
	require.Equal(t, []warpnet.WarpAddress{addr}, rec.addrInfo(id).Addrs)

	tampered := rec
	tampered.Addrs = []string{"/ip4/6.6.6.6/tcp/4001"}
	_, err = tampered.verify(time.Now())
	require.ErrorIs(t, err, errRecordSignature)

	_, err = rec.verify(time.Now().Add(recordMaxAge + time.Minute))
	require.ErrorIs(t, err, errRecordExpired)

	otherPriv, _ := newPeerKey(t)
	forged := rec
	forged = forged.sign(otherPriv)
	_, err = forged.verify(time.Now())
	require.ErrorIs(t, err, errRecordSignature)
}

func TestRecordFitsBEP44Limits(t *testing.T) {
	priv, id := newPeerKey(t)
	addrs := make([]warpnet.WarpAddress, 0, maxRecordAddrs+3)
	for range maxRecordAddrs + 3 {
		a, err := warpnet.NewMultiaddr("/ip6/2a03:b0c0:3:f0:0:3:2477:f000/tcp/65535")
		require.NoError(t, err)
		addrs = append(addrs, a)
	}
	rec := newPeerRecord(id, addrs, natSymmetric, time.Now())
	rec = rec.sign(priv)
	require.Len(t, rec.Addrs, maxRecordAddrs)
	require.LessOrEqual(t, len(bencode.MustMarshal(rec)), 1000)

	m := newMainline(context.Background(), nil, priv, mainlineConfig{network: strings.Repeat("long-private-network-name", 8)})
	require.LessOrEqual(t, len(m.knockSalt(id, knockSlots-1)), 64)
	require.LessOrEqual(t, len(m.boardSalt(time.Now().Unix()/3600, boardSlots-1)), 64)
	require.LessOrEqual(t, len(m.addrSalt()), 64)
}

func TestBoardKeyIsSharedByNetworkAndMajorVersion(t *testing.T) {
	priv, _ := newPeerKey(t)
	a := newMainline(context.Background(), nil, priv, mainlineConfig{network: "testnet"})
	b := newMainline(context.Background(), nil, priv, mainlineConfig{network: "testnet"})
	c := newMainline(context.Background(), nil, priv, mainlineConfig{network: "warpnet"})
	require.Equal(t, a.boardKey, b.boardKey)
	require.NotEqual(t, a.boardKey, c.boardKey)
}

func TestPutTraverseGetFrom(t *testing.T) {
	bootstrap := newLocalDHT(t, 6)
	writer := newClient(t, bootstrap)
	reader := newClient(t, bootstrap)

	priv, id := newPeerKey(t)
	pub := publicKeyBytes(priv.Public().(ed25519.PublicKey))
	salt := []byte("warpnet/testnet/addr")
	ctx := context.Background()

	rec := newPeerRecord(id, nil, natPreserved, time.Now())
	rec = rec.sign(priv)
	require.NoError(t, put(ctx, writer, priv, salt, rec, time.Hour))

	found := traverse(ctx, reader, pub, salt)
	require.NotNil(t, found.value)
	require.NotEmpty(t, found.closest)
	got, err := found.value.records[0].verify(time.Now())
	require.NoError(t, err)
	require.Equal(t, id, got)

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

func TestTracerWritesCSV(t *testing.T) {
	path := t.TempDir() + "/trace.csv"
	tr, err := newTracer(path)
	require.NoError(t, err)
	tr.local = "local"
	tr.trace(natPreserved, traceRow{event: eventPunchEnd, remote: "remote", remoteNAT: natSymmetric, duration: time.Second, result: "ok"})
	require.NoError(t, tr.close())

	tr, err = newTracer(path)
	require.NoError(t, err)
	tr.trace(natPreserved, traceRow{event: eventKnockSeen, result: "ok"})
	require.NoError(t, tr.close())

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, lines, 3, "one header, appended rows")
	require.Equal(t, strings.Join(traceHeader, ","), lines[0])
	require.Contains(t, lines[1], ",punch_end,local,remote,preserved,symmetric,1000,ok,")
}

func TestPutMergesRecordsOfDifferentPeers(t *testing.T) {
	bootstrap := newLocalDHT(t, 6)
	writer := newClient(t, bootstrap)
	shared, _ := newPeerKey(t)
	pub := publicKeyBytes(shared.Public().(ed25519.PublicKey))
	salt := []byte("warpnet/testnet/knock/x/0")
	ctx := context.Background()

	ids := make([]warpnet.WarpPeerID, 0, 3)
	for range 3 {
		priv, id := newPeerKey(t)
		rec := newPeerRecord(id, nil, natPreserved, time.Now())
		require.NoError(t, put(ctx, writer, shared, salt, rec.sign(priv), time.Minute))
		ids = append(ids, id)
	}

	found := traverse(ctx, writer, pub, salt)
	require.NotNil(t, found.value)
	got := make([]warpnet.WarpPeerID, 0, len(found.value.records))
	for _, rec := range found.value.records {
		id, err := rec.verify(time.Now())
		require.NoError(t, err)
		got = append(got, id)
	}
	require.ElementsMatch(t, ids, got)
}

func TestMergeRecordsDropsExpiredAndKeepsSize(t *testing.T) {
	now := time.Now()
	prev := &storedRecord{seq: now.UnixMilli() + 10}
	for i := range 10 {
		priv, id := newPeerKey(t)
		rec := newPeerRecord(id, nil, natPreserved, now.Add(-time.Duration(i)*time.Second))
		prev.records = append(prev.records, rec.sign(priv))
	}
	stale, staleID := newPeerKey(t)
	prev.records = append(prev.records, newPeerRecord(staleID, nil, natPreserved, now.Add(-time.Hour)).sign(stale))

	priv, id := newPeerKey(t)
	rec := newPeerRecord(id, nil, natPreserved, now).sign(priv)
	merged, err := mergeRecords(prev, rec, time.Minute)
	require.NoError(t, err)
	require.Greater(t, merged.seq, prev.seq)
	require.True(t, hasRecord(merged.records, rec))
	require.LessOrEqual(t, len(bencode.MustMarshal(merged.records)), maxValueSize)
	require.Greater(t, len(merged.records), 1)
	for _, r := range merged.records {
		require.NotEqual(t, string(staleID), string(r.ID))
	}
	for i := 1; i < len(merged.records)-1; i++ {
		require.GreaterOrEqual(t, merged.records[i].Time, merged.records[i+1].Time)
	}
}
