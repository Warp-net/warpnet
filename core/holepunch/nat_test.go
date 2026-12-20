// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

package holepunch

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/stretchr/testify/require"
)

// preservingObserver answers like a node behind no NAT: the observed address is
// the local one, every call from a new local port.
type preservingObserver struct {
	next int
}

func (r *preservingObserver) ObserveTargets(n int) []string {
	targets := make([]string, n)
	for i := range targets {
		targets[i] = fmt.Sprintf("11.0.0.1:%d", 6881+i)
	}
	return targets
}

func (r *preservingObserver) ObserveAddr(context.Context, string) (netip.AddrPort, netip.AddrPort, error) {
	r.next++
	local := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(40000+r.next)) //#nosec G115 -- a test port
	return local, local, nil
}

func TestProberTurnsObservedAddrsIntoObservations(t *testing.T) {
	o, err := prober{observer: &preservingObserver{}}.Probe(context.Background(), "11.0.0.1:6881")
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", o.ExtIP.String())
	require.Equal(t, o.LocalPort, o.ExtPort)
	require.Equal(t, "11.0.0.1:6881", o.Dest)
}

func TestProberNeedsTargets(t *testing.T) {
	_, err := prober{observer: &preservingObserver{}}.ProbeTargets(context.Background(), 0)
	require.ErrorIs(t, err, errNoTargets)
}

func TestNATAdvertisesListenPortOfPreservingMapping(t *testing.T) {
	n := newNATState(context.Background(), 4001, &preservingObserver{})
	t.Cleanup(n.close)
	_, ok := n.probe(context.Background())
	require.True(t, ok)
	listen, err := warpnet.NewMultiaddr("/ip4/127.0.0.1/tcp/4001")
	require.NoError(t, err)
	require.Equal(t, []warpnet.WarpAddress{listen}, n.addrs(), "loopback keeps the port: the listen port is reachable at the external IP")
}

func TestPrognosisSkipsUnpredictableNAT(t *testing.T) {
	n := newNATState(context.Background(), 4001, &preservingObserver{})
	t.Cleanup(n.close)
	require.False(t, n.predict(context.Background()), "a port-preserving mapping needs no prognosis")
	require.Equal(t, 8, n.best(time.Now()).Observations, "the probes reached the model")
}

func TestPrognosisExpiresWithThePunch(t *testing.T) {
	a, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/20001")
	require.NoError(t, err)
	n := &natState{prognosis: []warpnet.WarpAddress{a}, prognosisAt: time.Now()}
	require.Equal(t, []warpnet.WarpAddress{a}, n.addrs())
	n.prognosisAt = time.Now().Add(-punchWindow - time.Second)
	require.Empty(t, n.addrs())
}

func TestNATAdvertisesTheListenPortOnceTheIPIsKnown(t *testing.T) {
	listen, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/4001")
	require.NoError(t, err)
	ip := netip.MustParseAddr("11.0.1.1")
	require.Empty(t, (&natState{listenPort: 4001}).addrs(), "no probe saw the IP yet")
	for _, class := range []natpredict.Class{natpredict.ClassUnknown, natpredict.ClassPreserving, natpredict.ClassSequential} {
		n := &natState{class: class, extIP: ip, listenPort: 4001}
		require.Equal(t, []warpnet.WarpAddress{listen}, n.addrs(), "class %s: a peer that dials it opens its own NAT to us", class)
	}
}

func TestPrognosisTakesThePlaceOfTheListenPort(t *testing.T) {
	predicted, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/20001")
	require.NoError(t, err)
	n := &natState{
		class: natpredict.ClassSequential, extIP: netip.MustParseAddr("11.0.1.1"), listenPort: 4001,
		prognosis: []warpnet.WarpAddress{predicted}, prognosisAt: time.Now(),
	}
	require.Equal(t, []warpnet.WarpAddress{predicted}, n.addrs(), "every address within the dials libp2p runs at once")
	n.prognosisAt = time.Now().Add(-punchWindow - time.Second)
	require.NotContains(t, n.addrs(), predicted, "the prognosis expires with the punch")
}

func TestUnknownNATIsProbedAgainSoon(t *testing.T) {
	require.Equal(t, natRetry, (&natState{}).recheck())
	require.Equal(t, natRetry, (&natState{class: natpredict.ClassUnknown}).recheck())
	require.Equal(t, natRecheck, (&natState{class: natpredict.ClassSequential}).recheck())
}

func TestAddrsFactoryAddsTheNAT(t *testing.T) {
	own, err := warpnet.NewMultiaddr("/ip4/10.0.0.2/tcp/4001")
	require.NoError(t, err)
	require.Equal(t, []warpnet.WarpAddress{own}, NewHolePuncher(context.Background()).AddrsFactory([]warpnet.WarpAddress{own}))

	predicted, err := warpnet.NewMultiaddr("/ip4/11.0.1.1/tcp/20001")
	require.NoError(t, err)
	h := NewHolePuncher(context.Background())
	h.nat.Store(&natState{prognosis: []warpnet.WarpAddress{predicted}, prognosisAt: time.Now()})
	require.Equal(t, []warpnet.WarpAddress{own, predicted}, h.AddrsFactory([]warpnet.WarpAddress{own}))
}

func TestPunchWaitsForProbesInFlight(t *testing.T) {
	n := newNATState(context.Background(), 4001, &preservingObserver{})
	t.Cleanup(n.close)
	n.probing.Lock() // a series in flight
	done := make(chan struct{})
	go func() { n.predict(context.Background()); close(done) }()
	select {
	case <-done:
		t.Fatal("a prognosis returned while a series was probing")
	case <-time.After(200 * time.Millisecond):
	}
	n.probing.Unlock()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the prognosis never ran after the series")
	}
}
