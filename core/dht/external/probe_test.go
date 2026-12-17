//go:build mainlineprobe

// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package external

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	btdht "github.com/anacrolix/dht/v2"
	alog "github.com/anacrolix/log"
	"github.com/stretchr/testify/require"
)

type probeSample struct {
	at                time.Time
	pin, bin, po, bo  uint64
	cpu               time.Duration
	rssKiB, heapBytes uint64
	goroutines        int
}

func takeSample(c *countingConn) probeSample {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return probeSample{
		at:  time.Now(),
		pin: c.packetsIn.Load(), bin: c.bytesIn.Load(), po: c.packetsOut.Load(), bo: c.bytesOut.Load(),
		cpu:        time.Duration(ru.Utime.Nano() + ru.Stime.Nano()),
		rssKiB:     readRSS(),
		heapBytes:  ms.HeapInuse,
		goroutines: runtime.NumGoroutine(),
	}
}

func (a probeSample) delta(b probeSample, what string, ops int) string {
	ops = max(ops, 1)
	return fmt.Sprintf(
		"%-18s ops=%-3d wall=%-7s out=%d pkt/%d B in=%d pkt/%d B  per op: out %.1f pkt %.0f B, in %.1f pkt %.0f B  cpu=%s rss=%d MiB heap=%d MiB goroutines=%d",
		what, ops, b.at.Sub(a.at).Round(time.Millisecond),
		b.po-a.po, b.bo-a.bo, b.pin-a.pin, b.bin-a.bin,
		float64(b.po-a.po)/float64(ops), float64(b.bo-a.bo)/float64(ops),
		float64(b.pin-a.pin)/float64(ops), float64(b.bin-a.bin)/float64(ops),
		(b.cpu - a.cpu).Round(time.Millisecond), b.rssKiB/1024, b.heapBytes>>20, b.goroutines,
	)
}

func readRSS() uint64 {
	data, _ := os.ReadFile("/proc/self/status")
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			v, _ := strconv.ParseUint(strings.Fields(line)[1], 10, 64)
			return v
		}
	}
	return 0
}

// TestPublicMainlineCost measures what the Mainline client costs against the
// public BitTorrent DHT. It only reads: no put reaches the public DHT.
//
//	go test -tags mainlineprobe -run TestPublicMainlineCost -v -timeout 30m ./core/dht/
func TestPublicMainlineCost(t *testing.T) {
	idle := 5 * time.Minute
	if v, err := time.ParseDuration(os.Getenv("PROBE_IDLE")); err == nil {
		idle = v
	}
	pc, err := net.ListenPacket("udp4", ":0")
	require.NoError(t, err)
	conn := &countingConn{PacketConn: pc}
	cfg := btdht.NewDefaultServerConfig()
	cfg.Conn = conn
	cfg.Passive = true
	cfg.NoSecurity = true
	cfg.Logger = alog.Default.WithFilterLevel(alog.Error)
	s, err := btdht.NewServer(cfg)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	priv, _ := newPeerKey(t)
	m := NewMainline(ctx, priv, Network("probe"))
	boardPub := publicKeyBytes(m.boardKey.Public().(ed25519.PublicKey))
	report := []string{}
	start := takeSample(conn)

	before := takeSample(conn)
	_, err = s.BootstrapContext(ctx)
	require.NoError(t, err)
	after := takeSample(conn)
	report = append(report, before.delta(after, "bootstrap", 1)+fmt.Sprintf(" table=%d", s.NumNodes()))
	go s.TableMaintainer()

	before = takeSample(conn)
	ext, err := detectExternalAddr(ctx, s, pc.LocalAddr().(*net.UDPAddr).Port)
	after = takeSample(conn)
	report = append(report, before.delta(after, "nat_detect", 1)+fmt.Sprintf(" nat=%s err=%v", ext.nat, err))

	hour := time.Now().Unix() / 3600
	const traversals = 32
	before = takeSample(conn)
	var closest []storageNode
	for slot := range traversals {
		lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
		res := traverse(lookupCtx, s, boardPub, m.boardSalt(hour, slot))
		cancel()
		if len(res.closest) > len(closest) {
			closest = res.closest
		}
	}
	after = takeSample(conn)
	report = append(report, before.delta(after, "get_traversal", traversals))

	polls := 10
	nodes := closest[:min(len(closest), mailboxPollNodes)]
	before = takeSample(conn)
	for range polls {
		for slot := range knockSlots {
			getFrom(ctx, s, nodes, boardPub, m.knockSalt(priv.Public().(ed25519.PublicKey), slot), nil)
		}
	}
	after = takeSample(conn)
	report = append(report, before.delta(after, "mailbox_poll", polls))

	before = takeSample(conn)
	time.Sleep(idle)
	after = takeSample(conn)
	report = append(report, before.delta(after, "idle_"+idle.String(), 1)+fmt.Sprintf(" table=%d", s.NumNodes()))
	report = append(report, start.delta(after, "total", 1))

	for _, line := range report {
		t.Log(line)
	}
}
