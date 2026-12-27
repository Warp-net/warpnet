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

package warpnet

import (
	"context"
	"crypto/ed25519"
	"encoding/base32"
	"errors"
	"fmt"
	"github.com/libp2p/go-libp2p/x/rate"
	gonet "net"
	"net/netip"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/Warp-net/warpnet/database/datastore"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/docker/go-units"
	"github.com/ipfs/boxo/bitswap"
	bitswapNetwork "github.com/ipfs/boxo/bitswap/network"
	"github.com/ipfs/boxo/bitswap/network/bsnet"
	"github.com/ipfs/boxo/blockservice"
	"github.com/ipfs/boxo/blockstore"
	"github.com/ipfs/boxo/exchange"
	"github.com/ipfs/boxo/ipld/merkledag"
	"github.com/ipfs/go-cid"
	format "github.com/ipfs/go-ipld-format"
	"github.com/libp2p/go-libp2p"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p-kad-dht/records"
	kbucket "github.com/libp2p/go-libp2p-kbucket"
	pubsub "github.com/libp2p/go-libp2p-pubsub"
	coreconnmgr "github.com/libp2p/go-libp2p/core/connmgr"
	"github.com/libp2p/go-libp2p/core/control"
	p2pCrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/discovery"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/pnet"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/core/routing"
	"github.com/libp2p/go-libp2p/p2p/host/autonat"
	// "github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoreds" is deprecated: The database-backed peerstore will be removed from go-libp2p in the future. Use the memory peerstore (pstoremem) instead. For more details see https://github.com/libp2p/go-libp2p/issues/2329 and https://github.com/libp2p/go-libp2p/issues/2355.
	"github.com/libp2p/go-libp2p/p2p/host/peerstore/pstoreds" //nolint:staticcheck
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"

	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"github.com/multiformats/go-multiaddr"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/net"
	log "github.com/sirupsen/logrus"
	"go.uber.org/fx"
)

var (
	ErrAllDialsFailed = swarm.ErrAllDialsFailed
	ErrLookupFailure  = kbucket.ErrLookupFailure
)

type relayStatus string

const (
	RelayNode     = "relay"
	ModeratorNode = "moderator"
	MemberNode    = "member"

	WarpnetName = "warpnet"
	NoiseID     = noise.ID

	Connected    = network.Connected
	Limited      = network.Limited
	Disconnected = network.NotConnected

	P_IP4     = multiaddr.P_IP4
	P_IP6     = multiaddr.P_IP6
	P_TCP     = multiaddr.P_TCP
	P_P2P     = multiaddr.P_P2P
	P_CIRCUIT = multiaddr.P_CIRCUIT

	DirInbound = network.DirInbound

	PermanentTTL = peerstore.PermanentAddrTTL

	ErrNodeIsOffline   WarpError = "node is offline"
	ErrEmptyNodeId     WarpError = "node id is empty"
	ErrMalformedNodeId WarpError = "node id is malformed"
	ErrNotImplemented  WarpError = "not implemented"
	ErrPeerBlocked     WarpError = "peer is blocked"

	ReachabilityPublic  WarpReachability = network.ReachabilityPublic
	ReachabilityPrivate WarpReachability = network.ReachabilityPrivate
	ReachabilityUnknown WarpReachability = network.ReachabilityUnknown

	RelayStatusOff     relayStatus = "off"
	RelayStatusWaiting relayStatus = "waiting"
	RelayStatusRunning relayStatus = "running"
)

var (
	privateBlocks = []string{
		"10.0.0.0/8", // VPN
		"172.16.0.0/12",
		"192.168.0.0/16", // private network
		"100.64.0.0/10",  // CG-NAT
		"127.0.0.0/8",    // local
		"169.254.0.0/16", // link-local
	}
)

type WarpError string

func (e WarpError) Error() string {
	return string(e)
}

// interfaces
type (
	WarpRelayCloser interface {
		Close() error
	}
	WarpGossiper interface {
		Close() error
	}
)

type (
	WarpMDNS        mdns.Service
	WarpPrivateKey  p2pCrypto.PrivKey
	WarpRoutingFunc func(node P2PNode) (WarpPeerRouting, error)

	WarpMessage          = pubsub.Message
	WarpReachability     = network.Reachability
	WarpOption           = libp2p.Option
	WarpLimiterConfig    = rcmgr.PartialLimitConfig
	TCPTransport         = tcp.TcpTransport
	TCPOption            = tcp.Option
	Swarm                = swarm.Swarm
	SwarmOption          = swarm.Option
	PSK                  = pnet.PSK
	WarpProtocolID       = protocol.ID
	WarpStream           = network.Stream
	StreamHandler        = network.StreamHandler
	WarpBatching         = datastore.Batching
	WarpProviderStore    = records.ProviderStore
	WarpAddrInfo         = peer.AddrInfo
	WarpConn             = network.Conn
	WarpConnStats        = network.ConnStats
	WarpCID              = cid.Cid
	WarpStreamStats      = network.Stats
	WarpPeerRouting      = routing.PeerRouting
	WarpPeerstore        = peerstore.Peerstore
	WarpProtocolSwitch   = protocol.Switch
	WarpNetwork          = network.Network
	WarpPeerID           = peer.ID
	WarpDHT              = dht.IpfsDHT
	WarpAddress          = multiaddr.Multiaddr
	WarpConnManager      = coreconnmgr.ConnManager
	WarpTagInfo          = coreconnmgr.TagInfo
	WarpEventBus         = event.Bus
	WarpEmitter          = event.Emitter
	WarpIDService        = identify.IDService
	WarpAutoNAT          = autonat.AutoNAT
	P2PNode              = host.Host
	Discovery            = discovery.Discovery
	WarpConnectionGater  = coreconnmgr.ConnectionGater
	WarpDirection        = network.Direction
	WarpConnMultiaddrs   = network.ConnMultiaddrs
	WarpDisconnectReason = control.DisconnectReason
	WarpNotifyBundle     = network.NotifyBundle
	WarpLifecycle        = fx.Lifecycle
	WarpHook             = fx.Hook
)

type WarpStreamBody struct {
	WarpStream

	MessageId   string
	PairedAlias bool
}

func (b *WarpStreamBody) IsPairedAlias() bool { return b.PairedAlias }

type PairedAliasStream interface {
	IsPairedAlias() bool
}

type WarpHandlerFunc func(msg []byte, s WarpStream) (any, error)

type WarpStreamHandler struct {
	Path    WarpProtocolID
	Handler WarpHandlerFunc
}

//nolint:staticcheck
func (wh *WarpStreamHandler) IsValid() bool {
	if !strings.HasPrefix(string(wh.Path), "/") { //nolint:staticcheck
		return false
	}
	if !(strings.Contains(string(wh.Path), "get") || //nolint:staticcheck
		strings.Contains(string(wh.Path), "delete") || //nolint:staticcheck
		strings.Contains(string(wh.Path), "post")) { //nolint:staticcheck
		return false
	}
	if !(strings.Contains(string(wh.Path), "private") || //nolint:staticcheck
		strings.Contains(string(wh.Path), "internal") || //nolint:staticcheck
		strings.Contains(string(wh.Path), "public")) { //nolint:staticcheck
		return false
	}
	return true
}

func (wh *WarpStreamHandler) String() string {
	return fmt.Sprintf("%s %T", wh.Path, wh.Handler)
}

const ErrForeignAuthor = WarpError("event did not come from its author's node")

const ErrBadNodeIdChange = WarpError("the NodeId changes do not verify")

func VerifyAuthorship(s WarpStream, actorNodeId string) error {
	if actorNodeId == "" || s == nil || s.Conn() == nil {
		return ErrForeignAuthor
	}
	if actorNodeId == s.Conn().RemotePeer().String() {
		return nil
	}
	p, ok := s.(PairedAliasStream)
	if ok && p.IsPairedAlias() && actorNodeId == s.Conn().LocalPeer().String() {
		return nil
	}
	return ErrForeignAuthor
}

// AliasIDs lists the devices paired to a node. An id that does not parse is
// dropped rather than failing the whole NodeInfo: back compat, older nodes
// sent every alias base58-encoded twice and discovery dropped such a peer.
type AliasIDs []WarpPeerID

func (a *AliasIDs) UnmarshalJSON(data []byte) error {
	var raw []string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	var ids AliasIDs
	for _, s := range raw {
		id := FromStringToPeerID(s)
		if id == "" {
			continue
		}
		ids = append(ids, id)
	}
	*a = ids
	return nil
}

type NodeInfo struct {
	Type           string           `json:"type"`
	OwnerId        string           `json:"owner_id"`
	ID             WarpPeerID       `json:"node_id"`
	Aliases        AliasIDs         `json:"aliases"`
	Version        *semver.Version  `json:"version"`
	Addresses      []string         `json:"addresses"`
	StartTime      time.Time        `json:"start_time"`
	RelayState     relayStatus      `json:"relay_state"`
	BootstrapPeers []WarpAddrInfo   `json:"bootstrap_peers"`
	Reachability   WarpReachability `json:"reachability"`
	Protocols      []WarpProtocolID `json:"protocols"`
	Network        string           `json:"network,omitempty"`
}

func (ni NodeInfo) IsRelay() bool {
	return ni.Type == RelayNode ||
		ni.OwnerId == RelayNode || // back compat: relays before NodeInfo.Type marked the role in OwnerId ("relay")
		ni.OwnerId == "bootstrap" // back compat: oldest relays used OwnerId "bootstrap"
}
func (ni NodeInfo) IsModerator() bool {
	return ni.Type == ModeratorNode
}

type NodeMetrics struct {
	UserId          string          `json:"user_id"`
	NodeID          WarpPeerID      `json:"node_id"`
	Version         *semver.Version `json:"version"`
	PublicAddresses string          `json:"public_addresses"`
	RelayState      relayStatus     `json:"relay_state"`

	StartTime string `json:"start_time"`

	NetworkState string `json:"network_state"`

	DatabaseStats map[string]string `json:"database_stats"`
	MemoryStats   map[string]string `json:"memory_stats"`
	CPUStats      map[string]string `json:"cpu_stats"`

	BytesSent     uint64 `json:"bytes_sent"`
	BytesReceived uint64 `json:"bytes_received"`

	PeersOnline int `json:"peers_online"`
	PeersStored int `json:"peers_stored"`
}

func NewP2PNode(opts ...libp2p.Option) (P2PNode, error) {
	return libp2p.New(opts...)
}

func NewResourceManager(limiter rcmgr.Limiter) (network.ResourceManager, error) {
	perSubnet := subnetConnLimit(limiter)
	return rcmgr.NewResourceManager(
		limiter,
		rcmgr.WithLimitPerSubnet(
			[]rcmgr.ConnLimitPerSubnet{{PrefixLength: 32, ConnCount: perSubnet}},
			[]rcmgr.ConnLimitPerSubnet{
				{PrefixLength: 56, ConnCount: perSubnet},
				{PrefixLength: 48, ConnCount: perSubnet * 8},
			},
		),
		rcmgr.WithConnRateLimiters(newSubnetRateLimiter(perSubnet)),
		rcmgr.WithMetricsDisabled(),
	)
}

const minConnsPerSubnet = 64

func subnetConnLimit(limiter rcmgr.Limiter) int {
	inbound := limiter.GetSystemLimits().GetConnLimit(network.DirInbound)
	limit := max(inbound/4, minConnsPerSubnet)
	return min(limit, inbound)
}

func newSubnetRateLimiter(perSubnet int) *rate.Limiter {
	subnet := rate.Limit{RPS: 1, Burst: perSubnet}
	return &rate.Limiter{
		NetworkPrefixLimits: []rate.PrefixLimit{
			{Prefix: netip.MustParsePrefix("127.0.0.0/8")},
			{Prefix: netip.MustParsePrefix("::1/128")},
		},
		SubnetRateLimiter: rate.SubnetLimiter{
			IPv4SubnetLimits: []rate.SubnetLimit{{PrefixLength: 32, Limit: subnet}},
			IPv6SubnetLimits: []rate.SubnetLimit{
				{PrefixLength: 56, Limit: subnet},
				{PrefixLength: 48, Limit: rate.Limit{RPS: 1, Burst: perSubnet * 8}},
			},
			GracePeriod: time.Minute,
		},
	}
}

func GetMacAddr() string {
	ifas, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var as []string
	for _, ifa := range ifas {
		a := ifa.HardwareAddr
		if a != "" {
			as = append(as, a)
		}
	}
	return strings.Join(as, ",")
}

func GetMemoryStats() map[string]string {
	memStats := runtime.MemStats{}
	runtime.ReadMemStats(&memStats)

	return map[string]string{
		"heap":    units.HumanSize(float64(memStats.Alloc)),
		"stack":   units.HumanSize(float64(memStats.StackInuse)),
		"last_gc": time.Unix(0, int64(memStats.LastGC)).Format(time.DateTime), //#nosec
	}
}

func GetCPUStats() map[string]string {
	cpuNum := strconv.Itoa(runtime.NumCPU())

	stats := map[string]string{
		"num": cpuNum,
	}

	percentages, err := cpu.Percent(time.Second, false)
	if err != nil {
		log.Error("could not get CPU usage percent", err)
		return stats
	}
	if len(percentages) == 0 {
		return stats
	}
	usage := strconv.FormatFloat(percentages[0], 'f', -1, 64)
	stats["usage"] = usage
	return stats
}

func GetNetworkIO() (bytesSent uint64, bytesRecv uint64) {
	ioCounters, err := net.IOCounters(false)
	if err != nil {
		log.Error("could not get network io counters", err)
		return 0, 0
	}
	if len(ioCounters) == 0 {
		return 0, 0
	}
	stats := ioCounters[0]
	return stats.BytesSent, stats.BytesRecv
}

func FromStringToPeerID(s string) WarpPeerID {
	peerID, err := peer.Decode(s)
	if err != nil {
		return ""
	}
	return peerID
}

func FromIDToPubKey(id peer.ID) ed25519.PublicKey {
	pubKey, _ := id.ExtractPublicKey()
	if pubKey == nil {
		return []byte{}
	}
	rawPubKey, _ := pubKey.Raw()
	return rawPubKey
}

func FromBytesToPeerID(b []byte) WarpPeerID {
	peerID, err := peer.IDFromBytes(b)
	if err != nil {
		return ""
	}
	return peerID
}

func NewMultiaddr(s string) (a multiaddr.Multiaddr, err error) {
	return multiaddr.NewMultiaddr(s)
}

func IDFromPublicKey(pk ed25519.PublicKey) (WarpPeerID, error) {
	pub, err := p2pCrypto.UnmarshalEd25519PublicKey(pk)
	if err != nil {
		return "", err
	}
	return peer.IDFromPublicKey(pub)
}

func SignNodeIdChange(userId string, chain []domain.NodeIdChange, oldKey, newKey ed25519.PrivateKey) (domain.NodeIdChange, error) {
	from, err := IDFromPublicKey(oldKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	to, err := IDFromPublicKey(newKey.Public().(ed25519.PublicKey))
	if err != nil {
		return domain.NodeIdChange{}, err
	}
	change := domain.NodeIdChange{
		UserId:   userId,
		From:     from.String(),
		To:       to.String(),
		Seq:      uint64(len(chain)) + 1,
		IssuedAt: time.Now().UTC(),
	}
	if len(chain) > 0 {
		change.Prev = chain[len(chain)-1].Hash()
	}
	payload := change.BuildPayload()
	change.FromSig = ed25519.Sign(oldKey, payload)
	change.ToSig = ed25519.Sign(newKey, payload)
	return change, nil
}

func VerifyNodeIdChanges(chain []domain.NodeIdChange) error {
	for _, change := range chain {
		payload := change.BuildPayload()
		signed := [2]struct {
			nodeId string
			sig    []byte
		}{{change.From, change.FromSig}, {change.To, change.ToSig}}
		for _, s := range signed {
			id := FromStringToPeerID(s.nodeId)
			if id == "" || id.String() != s.nodeId {
				return ErrBadNodeIdChange
			}
			pub := FromIDToPubKey(id)
			if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, payload, s.sig) {
				return ErrBadNodeIdChange
			}
		}
	}
	return nil
}

func AddrInfoFromPublicKey(pk ed25519.PublicKey, addrs []string) (WarpAddrInfo, error) {
	id, err := IDFromPublicKey(pk)
	if err != nil {
		return WarpAddrInfo{}, err
	}
	info := WarpAddrInfo{ID: id}
	for _, s := range addrs {
		if a, err := NewMultiaddr(s); err == nil {
			info.Addrs = append(info.Addrs, a)
		}
	}
	return info, nil
}

func UnmarshalEd25519PublicKey(data []byte) (p2pCrypto.PubKey, error) {
	return p2pCrypto.UnmarshalEd25519PublicKey(data)
}

func AddrInfoFromP2pAddr(m multiaddr.Multiaddr) (*WarpAddrInfo, error) {
	return peer.AddrInfoFromP2pAddr(m)
}

func AddrInfoFromString(s string) (*WarpAddrInfo, error) {
	return peer.AddrInfoFromString(s)
}

// AddrInfosFromStrings merges the addresses of one peer, listed once per
// address family, into a single AddrInfo, keeping the order peers first appear in.
func AddrInfosFromStrings(addrs []string) ([]WarpAddrInfo, error) {
	infos := make([]WarpAddrInfo, 0, len(addrs))
	for _, addr := range addrs {
		info, err := peer.AddrInfoFromString(addr)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(infos, func(known WarpAddrInfo) bool { return known.ID == info.ID })
		if i < 0 {
			infos = append(infos, *info)
			continue
		}
		infos[i].Addrs = append(infos[i].Addrs, info.Addrs...)
	}
	return infos, nil
}

func NewPeerstore(ctx context.Context, db WarpBatching) (WarpPeerstore, error) {
	store, err := pstoreds.NewPeerstore(ctx, db, pstoreds.DefaultOpts())
	return WarpPeerstore(store), err
}

type BlocklistStore interface {
	WarpBatching
	IsBlocklisted(peerId string) bool
}

func HideBlocklistedPeers(store BlocklistStore) WarpBatching {
	return blocklistHidingStore{store}
}

type blocklistHidingStore struct {
	BlocklistStore
}

func (s blocklistHidingStore) Get(ctx context.Context, key datastore.Key) ([]byte, error) {
	if s.isBlocklistedKey(key) {
		return nil, datastore.ErrNotFound
	}
	return s.BlocklistStore.Get(ctx, key)
}

func (s blocklistHidingStore) Has(ctx context.Context, key datastore.Key) (bool, error) {
	if s.isBlocklistedKey(key) {
		return false, nil
	}
	return s.BlocklistStore.Has(ctx, key)
}

func (s blocklistHidingStore) GetSize(ctx context.Context, key datastore.Key) (int, error) {
	if s.isBlocklistedKey(key) {
		return 0, datastore.ErrNotFound
	}
	return s.BlocklistStore.GetSize(ctx, key)
}

func (s blocklistHidingStore) Query(ctx context.Context, q datastore.Query) (datastore.Results, error) {
	q.Filters = append(slices.Clip(q.Filters), s)
	return s.BlocklistStore.Query(ctx, q)
}

func (s blocklistHidingStore) Filter(e datastore.DsEntry) bool {
	return !s.isBlocklistedKey(datastore.NewKey(e.Key))
}

func (s blocklistHidingStore) isBlocklistedKey(key datastore.Key) bool {
	namespaces := key.Namespaces()
	if len(namespaces) < 3 {
		return false
	}
	peerIdBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(namespaces[2])
	if err != nil {
		return false
	}
	id := FromBytesToPeerID(peerIdBytes)
	return id != "" && s.IsBlocklisted(id.String())
}

// MultiAddressIP is the IP a multiaddress points at: the peer's own for a direct
// address, the relay's for a circuit one. Nil when the address carries no IP.
func MultiAddressIP(maddr WarpAddress) gonet.IP {
	ipStr, err := maddr.ValueForProtocol(P_IP4)
	if err != nil {
		ipStr, err = maddr.ValueForProtocol(P_IP6)
		if err != nil {
			return nil
		}
	}
	return gonet.ParseIP(ipStr)
}

func IsPublicMultiAddress(maddr WarpAddress) bool {
	ip := MultiAddressIP(maddr)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		IsRelayAddress(ip.String()) {
		return false
	}

	for _, block := range privateBlocks {
		_, cidr, _ := gonet.ParseCIDR(block)
		if cidr.Contains(ip) {
			return false
		}
	}
	return true
}

func CollectPublicAddrs(host P2PNode) []string {
	addrs := host.Addrs()
	public := make([]string, 0, len(addrs))
	for _, a := range addrs {
		if !IsPublicMultiAddress(a) || IsRelayMultiaddress(a) {
			continue
		}
		if _, err := a.ValueForProtocol(P_IP4); err != nil {
			continue
		}
		if !slices.Contains(public, a.String()) {
			public = append(public, a.String())
		}
	}
	return public
}

func IsDirectlyConnected(n WarpNetwork, id WarpPeerID) bool {
	for _, c := range n.ConnsToPeer(id) {
		if !c.Stat().Limited && !IsRelayMultiaddress(c.RemoteMultiaddr()) {
			return true
		}
	}
	return false
}

func IsRelayAddress(addr string) bool {
	return strings.Contains(addr, "p2p-circuit")
}

type EvtReservationRefused struct {
	RelayNodeId WarpPeerID
	PeerId      WarpPeerID
}

func IsRelayMultiaddress(maddr multiaddr.Multiaddr) bool {
	return strings.Contains(maddr.String(), "p2p-circuit")
}

func IsNoAddressesError(err error) bool {
	return errors.Is(err, routing.ErrNotFound)
}

func NewBitswapNetwork(host host.Host, opts ...bsnet.NetOpt) bitswapNetwork.BitSwapNetwork {
	return bsnet.NewFromIpfsHost(host, opts...)
}

// BitswapPrefix scopes a bitswap stack to protocol IDs of its own. Starting a
// stack registers the bitswap protocols with host.SetStreamHandler, so two
// stacks sharing a host take the handlers from each other and the one that
// registered first stops answering block requests.
func BitswapPrefix(prefix string) bsnet.NetOpt {
	return bsnet.Prefix(protocol.ID(prefix))
}

// NewBitswapExchange returns the concrete *bitswap.Bitswap (which
// also satisfies exchange.Interface) so callers can invoke
// bitswap-only methods such as PeerConnected/PeerDisconnected.
// That is required to replay already-connected libp2p peers into
// bitswap's PeerManager — see core/crdt for the cold-start race
// this fixes.
func NewBitswapExchange(
	ctx context.Context,
	net bitswapNetwork.BitSwapNetwork,
	providerFinder routing.ContentDiscovery,
	bstore blockstore.Blockstore,
	opts ...bitswap.Option,
) *bitswap.Bitswap {
	return bitswap.New(ctx, net, providerFinder, bstore, opts...)
}

func NewBlockService(bs blockstore.Blockstore, ex exchange.Interface, opts ...blockservice.Option) blockservice.BlockService {
	return blockservice.New(bs, ex, opts...)
}

func NewDAGService(bs blockservice.BlockService) format.DAGService {
	return merkledag.NewDAGService(bs)
}
