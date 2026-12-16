//nolint:all
package warpnet

import (
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	libp2pConfig "github.com/libp2p/go-libp2p/config"
	"github.com/stretchr/testify/require"
)

// An IPv4-only node must keep dialing /ip6/ circuit addrs: the relay hop can
// reuse an existing IPv4 connection, so the IPv6 black hole detector stays off.
func TestCommonOptionsDisableIPv6BlackHoleDetector(t *testing.T) {
	var cfg libp2pConfig.Config
	require.NoError(t, cfg.Apply(CommonOptions...))
	require.True(t, cfg.CustomIPv6BlackHoleSuccessCounter)
	require.Nil(t, cfg.IPv6BlackHoleSuccessCounter)
}

func TestSetPrivateDurationFieldReportsMissingField(t *testing.T) {
	err := setPrivateDurationField(&Swarm{}, "thisFieldDoesNotExist", time.Second)
	require.ErrorIs(t, err, ErrFieldNotFound)
}

// The relay hands the same bootstrap slice to the DHT, so dropping itself must
// not rewrite the caller's list.
func TestEnableAutoRelayWithPeerSourceKeepsCallerList(t *testing.T) {
	self := FromStringToPeerID("12D3KooWMKZFrp1BDKg9amtkv5zWnLhuUXN32nhqMvbtMdV2hz7j")
	other := FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")
	static := []WarpAddrInfo{{ID: self}, {ID: other}}

	var cfg libp2pConfig.Config
	require.NoError(t, cfg.Apply(EnableAutoRelayWithPeerSource(static, self, nil)()))
	require.True(t, cfg.EnableAutoRelay)
	require.Equal(t, []WarpAddrInfo{{ID: self}, {ID: other}}, static)
}

// A node behind NAT must reserve a slot on a relay it found later when the
// bootstrap relay is out of reach.
func TestEnableAutoRelayWithPeerSourceReservesOnFoundRelay(t *testing.T) {
	relay, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.EnableRelayService(),
		libp2p.ForceReachabilityPublic(),
	)
	require.NoError(t, err)
	defer relay.Close()

	unreachable := FromStringToPeerID("12D3KooWSjbYrsVoXzJcEtmgJLMVCbPXMzJmNN1JkEZB9LJ2rnmU")
	found := func() []WarpAddrInfo {
		return []WarpAddrInfo{{ID: relay.ID(), Addrs: relay.Addrs()}}
	}
	natted, err := libp2p.New(
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
		libp2p.ForceReachabilityPrivate(),
		EnableAutoRelayWithPeerSource([]WarpAddrInfo{{ID: unreachable}}, "", found)(),
	)
	require.NoError(t, err)
	defer natted.Close()

	require.Eventually(t, func() bool {
		return natted.ConnManager().IsProtected(relay.ID(), "autorelay")
	}, 30*time.Second, 100*time.Millisecond)
}
