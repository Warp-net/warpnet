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

package stream

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/Warp-net/warpnet/core/bridge"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/retrier"
	"github.com/Warp-net/warpnet/security"
	"github.com/docker/go-units"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multistream"
	"github.com/oklog/ulid/v2"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

const (
	sendTimeout    = 10 * time.Second
	retryBudget    = 10 * time.Second
	maxSendRetries = 5

	// offlineCacheTTL is how long a peer stays short-circuited as offline
	// before Send probes it again (half-open backstop when no reconnect
	// event arrives). offlineCacheSize bounds the number of tracked peers.
	offlineCacheTTL  = 30 * time.Second
	offlineCacheSize = 1024

	controlReadTimeout  = 15 * time.Second
	mediaReadTimeout    = 5 * time.Minute
	responseReadTimeout = 2 * time.Minute
)

const ErrResponseRead = warpnet.WarpError("stream: response read failed after request delivered")
const ErrPayloadTooLarge = warpnet.WarpError("stream: payload exceeds the route limit")

type NodeStreamer interface {
	NewStream(ctx context.Context, p warpnet.WarpPeerID, pids ...warpnet.WarpProtocolID) (warpnet.WarpStream, error)
	Network() network.Network
	ID() warpnet.WarpPeerID
	Mux() protocol.Switch
}

type streamPool struct {
	ctx               context.Context
	n                 NodeStreamer
	privKey           ed25519.PrivateKey
	clientPeerID      warpnet.WarpPeerID
	sf                singleflight.Group
	retrier           retrier.Retrier
	unstreamablePeers *expirable.LRU[string, struct{}]
}

func NewStreamPool(
	ctx context.Context,
	n NodeStreamer,
) (*streamPool, error) {
	privKey, err := n.Network().Peerstore().PrivKey(n.ID()).Raw()
	if err != nil {
		return nil, err
	}

	return &streamPool{
		ctx:               ctx,
		n:                 n,
		privKey:           privKey,
		retrier:           retrier.New(time.Second, maxSendRetries, retrier.FixedBackoff),
		unstreamablePeers: expirable.NewLRU[string, struct{}](offlineCacheSize, nil, offlineCacheTTL),
	}, nil
}

func (p *streamPool) Send(peerAddr warpnet.WarpAddrInfo, r WarpRoute, data []byte) ([]byte, error) {
	if p == nil {
		return nil, warpnet.WarpError("nil stream pool")
	}
	if p.ctx.Err() != nil {
		return nil, p.ctx.Err()
	}

	// Short-circuit peers already known to be unstreamable: skip the dial and
	// its sendTimeout wait until the peer is seen streamable again (a
	// successful send or a reconnect via SetStreamable) or the mark expires.
	if p.isUnstreamable(peerAddr.ID) {
		return nil, warpnet.ErrNodeIsOffline
	}

	key := string(r) + "\x00" + peerAddr.ID.String() + "\x00" + hashBody(data)
	v, err, _ := p.sf.Do(key, func() (any, error) {
		return p.sendWithRetry(peerAddr, r, data)
	})
	switch {
	case errors.Is(err, warpnet.ErrNodeIsOffline):
		// A connection that came up while the dial hung has already cleared
		// the mark; marking it again would refuse a reachable peer.
		if c := p.n.Network().Connectedness(peerAddr.ID); c != warpnet.Connected && c != warpnet.Limited {
			p.SetUnstreamable(peerAddr.ID)
		}
	case err == nil, errors.Is(err, ErrResponseRead):
		// ErrResponseRead means the request reached the peer, so it is streamable.
		p.SetStreamable(peerAddr.ID)
	}
	if err != nil {
		return nil, err
	}
	bt, _ := v.([]byte)
	if !r.IsGet() && !IsRateLimited(bt) {
		p.ReportDelivery(r, data, true)
	}
	return bt, nil
}

// SetUnstreamable marks the peer as unstreamable so Send short-circuits to
// ErrNodeIsOffline instead of dialing, until it is seen streamable again or the
// cached mark expires.
func (p *streamPool) SetUnstreamable(id warpnet.WarpPeerID) {
	if p == nil || p.unstreamablePeers == nil {
		return
	}
	p.unstreamablePeers.Add(id.String(), struct{}{})
}

// SetStreamable clears any cached unstreamable mark so the next Send dials the
// peer again instead of short-circuiting. Called when the peer is seen to reconnect.
func (p *streamPool) SetStreamable(id warpnet.WarpPeerID) {
	if p == nil || p.unstreamablePeers == nil {
		return
	}
	p.unstreamablePeers.Remove(id.String())
}

func (p *streamPool) ReportDelivery(route WarpRoute, payload []byte, isDelivered bool) {
	pid := WarpRoute(event.PRIVATE_POST_DELIVERY).ProtocolID()
	if p == nil || p.n == nil || !slices.Contains(p.n.Mux().Protocols(), pid) {
		return
	}
	body, err := json.Marshal(event.DeliveryEvent{Path: string(route), Body: payload, IsDelivered: isDelivered})
	if err != nil {
		log.Errorf("stream: report delivery of %s: %v", route, err)
		return
	}
	msg := event.Message{
		Body:        body,
		MessageId:   ulid.Make().String(),
		NodeId:      p.n.ID().String(),
		Destination: event.PRIVATE_POST_DELIVERY,
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0",
	}
	msg.Signature = security.Sign(p.privKey, msg.SigningBytes())
	data, _ := json.Marshal(msg)

	client, server := NewLoopbackStream(p.n.ID(), p.n.ID(), pid)
	defer func() { _ = client.Close() }()
	_ = server.SetDeadline(time.Now().Add(sendTimeout))
	_ = client.SetDeadline(time.Now().Add(sendTimeout))
	go func() { _ = p.n.Mux().Handle(server) }()

	if err := multistream.SelectProtoOrFail(pid, client); err != nil {
		log.Errorf("stream: report delivery of %s: %v", route, err)
		return
	}
	if _, err := client.Write(data); err != nil {
		log.Errorf("stream: report delivery of %s: %v", route, err)
		return
	}
	closeWrite(client)
	_, _ = io.ReadAll(client)
}

func (p *streamPool) isUnstreamable(id warpnet.WarpPeerID) bool {
	if p == nil || p.unstreamablePeers == nil {
		return false
	}
	return p.unstreamablePeers.Contains(id.String())
}

func (p *streamPool) sendWithRetry(serverInfo warpnet.WarpAddrInfo, r WarpRoute, bodyBytes []byte) ([]byte, error) {
	msgID := ulid.Make().String()

	bt, err := p.send(serverInfo, r, bodyBytes, msgID)
	if errors.Is(err, ErrResponseRead) {
		log.Debugf("stream: peer %s: %s: retrying after a lost response", serverInfo.ID, r)
		bt, err = p.send(serverInfo, r, bodyBytes, msgID)
	}
	if err == nil || errors.Is(err, warpnet.ErrNodeIsOffline) || errors.Is(err, ErrResponseRead) {
		return bt, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), retryBudget)
	defer cancel()
	_ = p.retrier.Try(ctx, func() error {
		bt, err = p.send(serverInfo, r, bodyBytes, msgID)
		if errors.Is(err, warpnet.ErrNodeIsOffline) || errors.Is(err, ErrResponseRead) {
			return fmt.Errorf("%w: %w", err, retrier.ErrStopTrying)
		}
		return err
	})
	return bt, err
}

func hashBody(data []byte) string {
	h := fnv.New64a()
	_, _ = h.Write(data)
	return strconv.FormatUint(h.Sum64(), 16)
}

func (p *streamPool) send(
	serverInfo warpnet.WarpAddrInfo, r WarpRoute, bodyBytes []byte, msgID string,
) ([]byte, error) {
	if p.n == nil || serverInfo.String() == "" || r == "" {
		return nil, warpnet.WarpError("stream: parameters improperly configured")
	}

	if len(serverInfo.ID) > 52 {
		return nil, fmt.Errorf(
			"stream: %w: node id is too long: %s", warpnet.ErrMalformedNodeId, serverInfo.ID.String(),
		)
	}

	if err := serverInfo.ID.Validate(); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), sendTimeout)
	defer cancel()
	// Set before the dial, not only for an already limited peer: a dial that
	// lands on a relay would otherwise wait for a direct connection until
	// sendTimeout and report the peer offline.
	ctx = network.WithAllowLimitedConn(ctx, warpnet.WarpnetName)

	stream, err := p.n.NewStream(ctx, serverInfo.ID, r.ProtocolID())
	// No known addresses (routing.ErrNotFound), an empty DHT routing table
	// (kbucket.ErrLookupFailure), every dial failed (swarm.ErrAllDialsFailed),
	// or the dial hanging past sendTimeout (context.DeadlineExceeded) all mean
	// the peer is unreachable — offline.
	if warpnet.IsNoAddressesError(err) || errors.Is(err, warpnet.ErrLookupFailure) ||
		errors.Is(err, warpnet.ErrAllDialsFailed) || errors.Is(err, context.DeadlineExceeded) {
		return nil, fmt.Errorf("%s %w", serverInfo.ID.String(), warpnet.ErrNodeIsOffline)
	}
	if err != nil {
		log.Debugf("stream: new: failed to create stream: %v", err)
		return nil, fmt.Errorf("stream: new: %w", err)
	}
	defer closeStream(stream)

	if msgID == "" {
		msgID = ulid.Make().String()
	}
	body := json.RawMessage(bodyBytes)
	msg := event.Message{
		Body:        body,
		MessageId:   msgID,
		NodeId:      p.n.ID().String(),
		Destination: r.String(),
		Timestamp:   time.Now().UTC(),
		Version:     "0.0.0", // TODO event message version
	}
	msg.Signature = security.Sign(p.privKey, msg.SigningBytes())
	if serverInfo.ID.String() == bridge.GatewayNodeID() {
		if key, kerr := security.BridgeKey(p.privKey); kerr == nil {
			msg.BridgeKey = hex.EncodeToString(key)
		}
	}
	data, _ := json.Marshal(msg)

	if data != nil {
		log.Debugf("stream: sent to %s data with size %d\n", r, len(data))
		_, err = stream.Write(data)
	}
	closeWrite(stream)
	if err != nil {
		log.Errorf("stream: writing: %v", err)
		return nil, fmt.Errorf("stream: writing: %w", err)
	}

	_ = stream.SetReadDeadline(time.Now().Add(responseReadTimeout))
	resp, err := readLimited(stream, maxResponseSize(r))
	if err != nil {
		log.Debugf("stream: reading response from %s: %v", serverInfo.ID.String(), err)
		return nil, fmt.Errorf("%w: from %s: %w", ErrResponseRead, serverInfo.ID.String(), err)
	}

	return resp, nil
}

func closeStream(stream warpnet.WarpStream) {
	if err := stream.Close(); err != nil {
		log.Errorf("stream: closing: %s", err)
	}
}

const (
	MaxMediaSize   int64 = units.MiB * 50
	MaxListSize    int64 = units.MiB * 8
	MaxControlSize int64 = units.MiB
)

func maxRequestSize(r WarpRoute) int64 {
	switch r.String() {
	case event.PRIVATE_POST_UPLOAD_IMAGE, event.PRIVATE_POST_UPLOAD_VIDEO,
		event.PRIVATE_POST_UPLOAD_CHAT_IMAGE, event.PRIVATE_POST_UPLOAD_CHAT_VIDEO,
		event.PRIVATE_POST_IMPORT_TWITTER_TWEET, event.PRIVATE_GET_SPONSORED_BUYER:
		return MaxMediaSize
	}
	return MaxControlSize
}

func maxResponseSize(r WarpRoute) int64 {
	switch r.String() {
	case event.PUBLIC_GET_IMAGE, event.PUBLIC_GET_VIDEO,
		event.PUBLIC_GET_CHAT_IMAGE, event.PUBLIC_GET_CHAT_VIDEO,
		event.PUBLIC_GET_SPONSORED_IMAGE, event.PUBLIC_GET_SPONSORED_VIDEO:
		return MaxMediaSize
	}
	if r.IsGet() {
		return MaxListSize
	}
	return MaxControlSize
}

func ReadRequest(s warpnet.WarpStream) ([]byte, error) {
	limit := maxRequestSize(FromPrIDToRoute(s.Protocol()))
	if limit == MaxMediaSize {
		return readRequest(s, limit, mediaReadTimeout)
	}
	return readRequest(s, limit, controlReadTimeout)
}

func readRequest(s warpnet.WarpStream, limit int64, timeout time.Duration) ([]byte, error) {
	_ = s.SetReadDeadline(time.Now().Add(timeout))
	return readLimited(s, limit)
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrPayloadTooLarge
	}
	return data, nil
}

func closeWrite(s warpnet.WarpStream) {
	if err := s.CloseWrite(); err != nil {
		log.Errorf("stream: close write: %s", err)
	}
}
