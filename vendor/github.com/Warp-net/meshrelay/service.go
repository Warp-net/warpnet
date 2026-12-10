// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package meshrelay lets two member nodes behind NAT agree on a hole punch
// over a Meshtastic radio mesh instead of a circuit relay. It plays the relay's
// part in DCUtR: a few short radio messages, then both nodes open a TCP
// connection to each other at the same moment T, set ahead by the clock.
//
// The service is shaped after p2p/discovery/mdns of go-libp2p: Service,
// Notifee, a constructor, Start and Close. Punch has no mDNS counterpart.
package meshrelay

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Warp-net/meshrelay/core"
	"github.com/Warp-net/meshrelay/p2p"
	"github.com/Warp-net/meshrelay/wire"
)

const ServiceName = "warpnet"

type Service interface {
	Start() error
	io.Closer
}

// Notifee hears about Warpnet nodes found on the radio, as in mdns. Only the
// ID comes: HELLO carries no IP, addresses travel only inside PUNCH_*.
type Notifee interface {
	HandlePeerFound(p2p.AddrInfo)
}

// Error is a string error, so errors can be constants.
type Error string

func (e Error) Error() string {
	return string(e)
}

const (
	ErrNoRadio      Error = "meshrelay: no radio"
	ErrKeyType      Error = "meshrelay: host key must be ed25519"
	ErrNotStarted   Error = "meshrelay: service is not running"
	ErrSelf         Error = "meshrelay: cannot punch to self"
	ErrBackoff      Error = "meshrelay: peer is in backoff"
	ErrPeerNotFound Error = "meshrelay: peer is not heard on the radio"
	ErrNoPublicAddr Error = "meshrelay: no public address yet"
	ErrAckTimeout   Error = "meshrelay: no PUNCH_ACK before the start time"
	ErrClock        Error = "meshrelay: clocks differ beyond tolerance"
	ErrNoRemoteAddr Error = "meshrelay: peer sent no usable address"
	ErrSessionIdle  Error = "meshrelay: initiator went silent"
)

type NackError struct {
	Reason wire.Reason
}

func (e *NackError) Error() string {
	return "meshrelay: session refused: " + e.Reason.String()
}

type meshRelayService struct {
	host        p2p.Host
	radio       core.Radio
	serviceName string
	notifee     Notifee

	codec   wire.Codec
	key     ed25519.PrivateKey
	keyErr  error
	hello   []byte
	keyHash wire.KeyHash

	channel      uint32
	hops         uint32
	beacon       time.Duration
	timings      Timings
	refusals     *RadioRefusals
	tracer       EventTracer
	addrsFactory func() []p2p.Multiaddr
	allowPrivate bool
	log          core.Logger

	neighbors   *neighbors
	delta       *deltaEstimator
	helloReply  *limiter[uint32]
	whoHasSend  *limiter[p2p.PeerID]
	whoHasReply *limiter[uint32]
	replays     *limiter[wire.SessionID]

	mx         sync.Mutex
	sessions   map[p2p.PeerID]*session
	attempts   map[wire.SessionID]*session
	responders int

	ctx       context.Context
	ctxCancel context.CancelFunc
	wg        sync.WaitGroup
	started   atomic.Bool
}

var _ Service = (*meshRelayService)(nil)

// NewMeshRelayService mirrors mdns.NewMdnsService, plus the radio and
// options. The signing key is the host's own.
func NewMeshRelayService(h p2p.Host, radio core.Radio, serviceName string, notifee Notifee, opts ...Option) *meshRelayService {
	if serviceName == "" {
		serviceName = ServiceName
	}
	s := &meshRelayService{
		host:        h,
		radio:       radio,
		serviceName: serviceName,
		notifee:     notifee,
		codec:       wire.NewCodec(serviceName),
		channel:     DefaultChannel,
		beacon:      DefaultBeaconInterval,
		timings:     DefaultTimings(),
		refusals:    NewRadioRefusals(),
		log:         core.NopLogger{},
		sessions:    make(map[p2p.PeerID]*session),
		attempts:    make(map[wire.SessionID]*session),
	}
	for _, opt := range opts {
		opt(s)
	}
	s.neighbors = newNeighbors(s.timings.NeighborTTL)
	s.delta = newDeltaEstimator(s.timings)
	s.helloReply = newLimiter[uint32](s.timings.ReplyEvery)
	s.whoHasSend = newLimiter[p2p.PeerID](s.timings.WhoHasEvery)
	s.whoHasReply = newLimiter[uint32](s.timings.WhoHasReplyEvery)
	s.replays = newLimiter[wire.SessionID](2 * (s.timings.MaxDelta + s.timings.ResponderIdle))
	s.ctx, s.ctxCancel = context.WithCancel(context.Background())

	s.keyErr = s.initKey()
	return s
}

func (s *meshRelayService) initKey() error {
	if s.host == nil {
		return ErrKeyType
	}
	key := p2p.HostKey(s.host)
	if len(key) != ed25519.PrivateKeySize {
		return ErrKeyType
	}
	pub := wire.Key(key.Public().(ed25519.PublicKey))
	if id, err := p2p.IDFromPublicKey(pub[:]); err != nil || id != s.host.ID() {
		return ErrKeyType
	}
	s.key = key
	s.hello, s.keyHash = s.codec.MarshalHello(&wire.Hello{Key: pub}), wire.HashKey(pub)
	return nil
}

// Start runs the radio reader and the HELLO schedule. The radio must be
// connected already; Close does not close it.
func (s *meshRelayService) Start() error {
	if s.radio == nil {
		return ErrNoRadio
	}
	if s.keyErr != nil {
		return s.keyErr
	}
	if s.ctx.Err() != nil {
		return ErrNotStarted
	}
	if !s.started.CompareAndSwap(false, true) {
		return nil
	}
	s.wg.Add(3)
	go s.readLoop()
	go s.beaconLoop()
	go s.gcLoop()
	s.log.Infof("meshrelay: service started: node %d, channel %d, peer %s",
		s.radio.OwnNodeNum(), s.channel, s.host.ID())
	return nil
}

func (s *meshRelayService) Close() error {
	s.ctxCancel()
	s.wg.Wait()
	return nil
}

// Neighbors lists Warpnet nodes currently heard on the radio.
func (s *meshRelayService) Neighbors() []Neighbor {
	return s.neighbors.list(time.Now())
}

// RadioDelta is the lead time the next session will use.
func (s *meshRelayService) RadioDelta() time.Duration {
	return s.delta.delta()
}

func (s *meshRelayService) readLoop() {
	defer s.wg.Done()
	in := s.radio.Receive()
	for {
		select {
		case <-s.ctx.Done():
			return
		case pkt, ok := <-in:
			if !ok {
				s.log.Warnf("meshrelay: radio is gone, stopped reading")
				return
			}
			s.handlePacket(pkt)
		}
	}
}

func (s *meshRelayService) handlePacket(pkt core.RadioPacket) {
	own := s.radio.OwnNodeNum()
	if pkt.From == own {
		return
	}
	if pkt.Received.IsZero() {
		pkt.Received = time.Now()
	}
	msg, err := s.codec.Decode(pkt.Payload)
	if errors.Is(err, wire.ErrForeign) {
		return
	}
	if err != nil {
		s.bad(pkt.From, "", err.Error())
		return
	}

	switch m := msg.(type) {
	case *wire.Hello:
		if pkt.IsBroadcast() && pkt.Channel != s.channel {
			return
		}
		if !pkt.IsBroadcast() && pkt.To != own {
			return
		}
		s.handleHello(pkt, m)
	case *wire.WhoHas:
		if !pkt.IsBroadcast() || pkt.Channel != s.channel {
			return
		}
		s.handleWhoHas(pkt, m)
	default:
		// IP addresses travel only in direct, PKC-encrypted messages.
		if pkt.To != own {
			s.bad(pkt.From, "", msg.Type().String()+" outside a direct message")
			return
		}
		switch m := msg.(type) {
		case *wire.PunchReq:
			s.handlePunchReq(pkt, m)
		case *wire.PunchAck:
			s.handlePunchAck(pkt, m)
		case *wire.PunchNack:
			s.handlePunchNack(pkt, m)
		}
	}
}

func (s *meshRelayService) handleHello(pkt core.RadioPacket, m *wire.Hello) {
	id, err := p2p.IDFromPublicKey(m.Key[:])
	if err != nil || id == s.host.ID() {
		return
	}
	if s.found(id, pkt) && pkt.IsBroadcast() && s.helloReply.allow(pkt.From, pkt.Received) {
		// Answer a newcomer directly, the way the firmware answers a new
		// node with its NodeInfo: the newcomer learns its neighbours while
		// the air stays quiet.
		to := pkt.From
		s.after(randDuration(s.timings.ReplyJitter), func() { s.sendHello(to) })
	}
}

// found records a neighbour and tells the notifee about a new one.
func (s *meshRelayService) found(id p2p.PeerID, pkt core.RadioPacket) bool {
	if !s.neighbors.upsert(id, pkt.From, pkt.Hops, pkt.Received) {
		return false
	}
	s.log.Debugf("meshrelay: peer found: peer %s, node %d, hops %d", id, pkt.From, pkt.Hops)
	s.trace(id, PeerFoundEvt{NodeNum: pkt.From, Hops: pkt.Hops})
	if s.notifee != nil {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.notifee.HandlePeerFound(p2p.AddrInfo{ID: id})
		}()
	}
	return true
}

func (s *meshRelayService) handleWhoHas(pkt core.RadioPacket, m *wire.WhoHas) {
	if m.Hash != s.keyHash || !s.whoHasReply.allow(pkt.From, pkt.Received) {
		return
	}
	to := pkt.From
	s.after(0, func() { s.sendHello(to) })
}

func (s *meshRelayService) sendHello(to uint32) {
	if err := s.radio.Send(s.ctx, to, s.hello); err != nil {
		s.log.Warnf("meshrelay: failed to send HELLO: node %d: %v", to, err)
		return
	}
	s.trace("", HelloSentEvt{To: to})
}

// beaconLoop sends one HELLO at a random moment after start, so that a
// neighbourhood coming back after a power cut does not speak at once, then a
// HELLO every beacon interval ± jitter.
func (s *meshRelayService) beaconLoop() {
	defer s.wg.Done()
	wait := randDuration(s.timings.StartupJitter)
	for {
		if !s.sleep(wait) {
			return
		}
		s.broadcastHello()
		wait = jitter(s.beacon, s.timings.BeaconJitter)
	}
}

func (s *meshRelayService) broadcastHello() {
	for {
		u := s.radio.ChannelUtilization()
		if u <= PoliteChannelUtil {
			break
		}
		s.log.Debugf("meshrelay: channel is busy, HELLO postponed: utilization %.1f%%", u)
		if !s.sleep(jitter(s.timings.BusyRetry, 0.5)) {
			return
		}
	}
	if err := s.radio.Broadcast(s.ctx, s.channel, s.hops, s.hello); err != nil {
		s.log.Warnf("meshrelay: failed to broadcast HELLO: %v", err)
		return
	}
	s.trace("", HelloSentEvt{To: core.BroadcastAddr})
}

func (s *meshRelayService) gcLoop() {
	defer s.wg.Done()
	for s.sleep(time.Minute) {
		now := time.Now()
		s.neighbors.expire(now)
		s.helloReply.expire(now)
		s.whoHasSend.expire(now)
		s.whoHasReply.expire(now)
		s.replays.expire(now)
	}
}

func (s *meshRelayService) sleep(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *meshRelayService) after(d time.Duration, f func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if s.sleep(d) {
			f()
		}
	}()
}

func (s *meshRelayService) bad(from uint32, p p2p.PeerID, reason string) {
	s.log.Debugf("meshrelay: bad message: node %d, peer %s: %s", from, p, reason)
	s.trace(p, BadMessageEvt{From: from, Reason: reason})
}

func (s *meshRelayService) trace(p p2p.PeerID, evt any) {
	if s.tracer == nil {
		return
	}
	s.tracer.Trace(&Event{Time: time.Now(), Remote: p, Evt: evt})
}

// Punch agrees on a start time with p over the radio and opens a direct TCP
// connection to it at that time. A call for a peer that already has a session
// waits for that session.
func (s *meshRelayService) Punch(ctx context.Context, p p2p.PeerID) error {
	if !s.started.Load() || s.ctx.Err() != nil {
		return ErrNotStarted
	}
	if p == s.host.ID() {
		return ErrSelf
	}

	s.mx.Lock()
	if sess, ok := s.sessions[p]; ok {
		s.mx.Unlock()
		return sess.wait(ctx)
	}
	if !s.refusals.AllowSession(p) {
		s.mx.Unlock()
		return ErrBackoff
	}
	sess := newSession(p, RoleInitiator)
	s.sessions[p] = sess
	s.mx.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()

	err := s.runInitiator(ctx, sess)
	s.finish(sess, err)
	switch {
	case err == nil:
		s.refusals.Succeeded(p)
	case !errors.Is(err, context.Canceled):
		s.refusals.Failed(p)
	}
	return err
}

func (s *meshRelayService) finish(sess *session, err error) {
	s.mx.Lock()
	if s.sessions[sess.peer] == sess {
		delete(s.sessions, sess.peer)
	}
	for id, other := range s.attempts {
		if other == sess {
			delete(s.attempts, id)
		}
	}
	if sess.counted {
		s.responders--
	}
	// A request that came while the session was ending still gets an answer.
	select {
	case in := <-sess.reqs:
		if s.ctx.Err() == nil {
			s.startResponderLocked(sess.peer, in)
		}
	default:
	}
	s.mx.Unlock()

	sess.err = err
	close(sess.done)
}

func (s *meshRelayService) startResponderLocked(p p2p.PeerID, in reqIn) {
	sess := newSession(p, RoleResponder)
	sess.counted = true
	s.responders++
	s.sessions[p] = sess
	sess.reqs <- in

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.finish(sess, s.runResponder(s.ctx, sess, nil))
	}()
}

func (s *meshRelayService) runInitiator(ctx context.Context, sess *session) error {
	nb, err := s.resolve(ctx, sess.peer)
	if err != nil {
		return err
	}

	var lastErr error = ErrAckTimeout
	for attempt := 1; attempt <= s.timings.Attempts; attempt++ {
		select {
		case in := <-sess.reqs:
			return s.runResponder(ctx, sess, &in)
		default:
		}

		own := s.ownAddrs()
		if len(own) == 0 {
			return ErrNoPublicAddr
		}
		id := newSessionID()
		at := time.Now().Add(s.delta.delta()).Truncate(time.Millisecond)
		b, err := s.codec.SignPunchReq(&wire.PunchReq{
			Session: id, Peer: string(s.host.ID()), Addrs: toWire(own), At: at,
		}, s.key, nb.NodeNum)
		if err != nil {
			return err
		}

		s.mx.Lock()
		s.attempts[id] = sess
		s.mx.Unlock()

		sent := time.Now()
		if err := s.radio.Send(ctx, nb.NodeNum, b); err != nil {
			s.dropAttempt(id)
			return fmt.Errorf("meshrelay: send PUNCH_REQ: %w", err)
		}
		s.log.Infof("meshrelay: PUNCH_REQ sent: peer %s, node %d, session %s, attempt %d, start in %s",
			sess.peer, nb.NodeNum, id, attempt, at.Sub(sent))
		s.trace(sess.peer, PunchRequestSentEvt{Session: id, Attempt: attempt, At: at})

		in, takeover, err := s.awaitAck(ctx, sess, id, at)
		s.dropAttempt(id)
		switch {
		case err != nil:
			return err
		case takeover != nil:
			return s.runResponder(ctx, sess, takeover)
		case in == nil:
			s.delta.timeout()
			lastErr = ErrAckTimeout
			s.log.Warnf("meshrelay: no PUNCH_ACK in time: peer %s, session %s", sess.peer, id)
			continue
		case in.nack != nil:
			s.trace(sess.peer, PunchNackEvt{Session: id, Reason: in.nack.Reason})
			if in.nack.Reason == wire.ReasonConflict {
				// The peer started too and its session wins: answer it.
				return s.awaitTakeover(ctx, sess)
			}
			return &NackError{Reason: in.nack.Reason}
		}

		rtt := in.received.Sub(sent)
		s.delta.observe(rtt)
		at = in.ack.At
		s.log.Infof("meshrelay: PUNCH_ACK received: peer %s, session %s, radio rtt %s, start in %s",
			sess.peer, id, rtt, time.Until(at))
		s.trace(sess.peer, PunchAckEvt{Session: id, RTT: rtt, At: at})

		lead := time.Until(at)
		if lead > s.timings.MaxDelta+s.timings.ClockSkew {
			return ErrClock
		}
		if lead < -s.timings.ClockSkew {
			lastErr = ErrAckTimeout
			continue
		}
		addrs := pickAddrs(fromWire(in.ack.Addrs), s.allowPrivate)
		if len(addrs) == 0 {
			s.bad(nb.NodeNum, sess.peer, "PUNCH_ACK without usable addresses")
			return ErrNoRemoteAddr
		}
		if lastErr = s.punchSession(ctx, sess, addrs, at, RoleInitiator, id); lastErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return lastErr
}

func (s *meshRelayService) awaitTakeover(ctx context.Context, sess *session) error {
	t := time.NewTimer(s.timings.MaxDelta)
	defer t.Stop()
	select {
	case in := <-sess.reqs:
		return s.runResponder(ctx, sess, &in)
	case <-t.C:
		return &NackError{Reason: wire.ReasonConflict}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// awaitAck waits for the answer to attempt id until a little after T. It
// returns nil, nil, nil on timeout and a request when the peer takes over.
func (s *meshRelayService) awaitAck(
	ctx context.Context, sess *session, id wire.SessionID, at time.Time,
) (*ackIn, *reqIn, error) {
	deadline := time.NewTimer(time.Until(at.Add(s.timings.ClockSkew)))
	defer deadline.Stop()
	for {
		select {
		case in := <-sess.acks:
			if in.session != id {
				continue // a late answer to an earlier attempt
			}
			return &in, nil, nil
		case in := <-sess.reqs:
			return nil, &in, nil
		case <-deadline.C:
			return nil, nil, nil
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (s *meshRelayService) dropAttempt(id wire.SessionID) {
	s.mx.Lock()
	delete(s.attempts, id)
	s.mx.Unlock()
}

// resolve finds the board that answers for p: from the neighbour table or by
// asking with WHO_HAS.
func (s *meshRelayService) resolve(ctx context.Context, p p2p.PeerID) (Neighbor, error) {
	if nb, ok := s.neighbors.get(p, time.Now()); ok {
		return nb, nil
	}
	key, err := peerKey(p)
	if err != nil {
		return Neighbor{}, err
	}
	hash := wire.HashKey(key)

	heard, cancel := s.neighbors.wait(p)
	defer cancel()
	if s.whoHasSend.allow(p, time.Now()) {
		if err := s.radio.Broadcast(ctx, s.channel, s.hops, s.codec.MarshalWhoHas(&wire.WhoHas{Hash: hash})); err != nil {
			return Neighbor{}, fmt.Errorf("meshrelay: send WHO_HAS: %w", err)
		}
		s.log.Infof("meshrelay: WHO_HAS sent: peer %s", p)
		s.trace(p, WhoHasSentEvt{})
	}

	t := time.NewTimer(s.timings.WhoHasWait)
	defer t.Stop()
	select {
	case <-heard:
		if nb, ok := s.neighbors.get(p, time.Now()); ok {
			return nb, nil
		}
		return Neighbor{}, ErrPeerNotFound
	case <-t.C:
		return Neighbor{}, ErrPeerNotFound
	case <-ctx.Done():
		return Neighbor{}, ctx.Err()
	}
}

func (s *meshRelayService) handlePunchReq(pkt core.RadioPacket, m *wire.PunchReq) {
	p := p2p.PeerID(m.Peer)
	key, err := peerKey(p)
	if err == nil {
		err = s.codec.VerifyPunchReq(m, key, s.radio.OwnNodeNum())
	}
	if err != nil {
		s.bad(pkt.From, p, "PUNCH_REQ: "+err.Error())
		return
	}
	if p == s.host.ID() {
		return
	}
	if !s.replays.allow(m.Session, pkt.Received) {
		s.bad(pkt.From, p, "PUNCH_REQ: replayed session")
		return
	}
	s.log.Infof("meshrelay: PUNCH_REQ received: peer %s, node %d, session %s", p, pkt.From, m.Session)
	s.trace(p, PunchRequestReceivedEvt{Session: m.Session, At: m.At})

	s.found(p, pkt)

	if s.refusals.Blocked(p) {
		s.nack(pkt.From, p, m.Session, wire.ReasonRefused)
		return
	}
	addrs := pickAddrs(fromWire(m.Addrs), s.allowPrivate)
	if len(addrs) == 0 {
		s.bad(pkt.From, p, "PUNCH_REQ without usable addresses")
		s.nack(pkt.From, p, m.Session, wire.ReasonBadAddr)
		return
	}
	in := reqIn{req: m, addrs: addrs, from: pkt.From}

	s.mx.Lock()
	sess := s.sessions[p]
	switch {
	case sess == nil:
		if s.responders >= s.timings.MaxResponders {
			s.mx.Unlock()
			s.nack(pkt.From, p, m.Session, wire.ReasonBusy)
			return
		}
		s.startResponderLocked(p, in)
		s.mx.Unlock()

	case sess.role == RoleInitiator && s.host.ID() < p:
		// Both started at once: the session of the smaller peer ID wins.
		s.mx.Unlock()
		s.nack(pkt.From, p, m.Session, wire.ReasonConflict)

	default:
		// A new request means the initiator gave up on the previous
		// attempt: keep only the newest and stop the punch in progress.
		sess.role = RoleResponder
		select {
		case <-sess.reqs:
		default:
		}
		sess.reqs <- in
		if sess.cancelAttempt != nil {
			sess.cancelAttempt()
		}
		s.mx.Unlock()
	}
}

func (s *meshRelayService) runResponder(ctx context.Context, sess *session, first *reqIn) error {
	in := first
	var lastErr error = ErrSessionIdle
	for {
		if in == nil {
			t := time.NewTimer(s.timings.ResponderIdle)
			select {
			case r := <-sess.reqs:
				t.Stop()
				in = &r
			case <-t.C:
				return lastErr
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			}
		}

		id := in.req.Session
		at, reason, ok := s.acceptAt(in.req.At)
		own := s.ownAddrs()
		if ok && len(own) == 0 {
			reason, ok = wire.ReasonNoAddr, false
		}
		if !ok {
			s.nack(in.from, sess.peer, id, reason)
			return &NackError{Reason: reason}
		}

		b, err := s.codec.SignPunchAck(&wire.PunchAck{Session: id, Addrs: toWire(own), At: at}, s.key, in.from)
		if err != nil {
			return err
		}
		if err := s.radio.Send(ctx, in.from, b); err != nil {
			return fmt.Errorf("meshrelay: send PUNCH_ACK: %w", err)
		}
		s.log.Infof("meshrelay: PUNCH_ACK sent: peer %s, session %s, start in %s", sess.peer, id, time.Until(at))

		if lastErr = s.punchSession(ctx, sess, in.addrs, at, RoleResponder, id); lastErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		in = nil
	}
}

// acceptAt checks the requested start time. T too far ahead means the
// initiator's clock runs ahead; T already passed or too close means the radio
// was slow, and the responder sets a new T.
func (s *meshRelayService) acceptAt(at time.Time) (time.Time, wire.Reason, bool) {
	lead := time.Until(at)
	switch {
	case lead > s.timings.MaxDelta+s.timings.ClockSkew:
		return time.Time{}, wire.ReasonClock, false
	case lead < s.timings.MinLead:
		return time.Now().Add(s.delta.delta()).Truncate(time.Millisecond), 0, true
	}
	return at, 0, true
}

func (s *meshRelayService) handlePunchAck(pkt core.RadioPacket, m *wire.PunchAck) {
	sess := s.attempt(m.Session)
	if sess == nil {
		return
	}
	key, err := peerKey(sess.peer)
	if err == nil {
		err = s.codec.VerifyPunchAck(m, key, s.radio.OwnNodeNum())
	}
	if err != nil {
		s.bad(pkt.From, sess.peer, "PUNCH_ACK: "+err.Error())
		return
	}
	s.deliver(sess, ackIn{session: m.Session, ack: m, received: pkt.Received})
}

func (s *meshRelayService) handlePunchNack(pkt core.RadioPacket, m *wire.PunchNack) {
	sess := s.attempt(m.Session)
	if sess == nil {
		return
	}
	key, err := peerKey(sess.peer)
	if err == nil {
		err = s.codec.VerifyPunchNack(m, key, s.radio.OwnNodeNum())
	}
	if err != nil {
		s.bad(pkt.From, sess.peer, "PUNCH_NACK: "+err.Error())
		return
	}
	s.log.Infof("meshrelay: PUNCH_NACK received: peer %s, session %s, reason: %s", sess.peer, m.Session, m.Reason)
	s.deliver(sess, ackIn{session: m.Session, nack: m, received: pkt.Received})
}

func (s *meshRelayService) attempt(id wire.SessionID) *session {
	s.mx.Lock()
	defer s.mx.Unlock()
	return s.attempts[id]
}

func (s *meshRelayService) deliver(sess *session, in ackIn) {
	select {
	case sess.acks <- in:
	default:
	}
}

func (s *meshRelayService) nack(to uint32, p p2p.PeerID, id wire.SessionID, reason wire.Reason) {
	b, err := s.codec.SignPunchNack(&wire.PunchNack{Session: id, Reason: reason}, s.key, to)
	if err == nil {
		err = s.radio.Send(s.ctx, to, b)
	}
	if err != nil {
		s.log.Warnf("meshrelay: failed to send PUNCH_NACK: node %d: %v", to, err)
		return
	}
	s.log.Infof("meshrelay: PUNCH_NACK sent: peer %s, session %s, reason: %s", p, id, reason)
	s.trace(p, PunchNackEvt{Session: id, Reason: reason, Sent: true})
}

func (s *meshRelayService) ownAddrs() []p2p.Multiaddr {
	if s.addrsFactory != nil {
		return pickAddrs(s.addrsFactory(), s.allowPrivate)
	}
	return pickAddrs(p2p.HostAddrs(s.host), s.allowPrivate)
}

func (s *meshRelayService) punchSession(
	ctx context.Context, sess *session, addrs []p2p.Multiaddr, at time.Time, role Role, id wire.SessionID,
) error {
	ctx, cancel := context.WithCancel(ctx)
	s.mx.Lock()
	sess.cancelAttempt = cancel
	s.mx.Unlock()
	defer func() {
		s.mx.Lock()
		sess.cancelAttempt = nil
		s.mx.Unlock()
		cancel()
	}()
	return s.punchAt(ctx, sess.peer, addrs, at, role, id)
}

func (s *meshRelayService) punchAt(
	ctx context.Context, p p2p.PeerID, addrs []p2p.Multiaddr, at time.Time, role Role, id wire.SessionID,
) error {
	strs := make([]string, 0, len(addrs))
	for _, a := range addrs {
		strs = append(strs, a.String())
	}
	if !sleepUntil(ctx, at) {
		return ctx.Err()
	}
	start := time.Now()
	s.trace(p, PunchStartEvt{Session: id, Role: role, Late: start.Sub(at), Addrs: strs})

	cctx, cancel := context.WithTimeout(ctx, s.timings.PunchWindow)
	err := p2p.HolePunchConnect(cctx, s.host, p2p.AddrInfo{ID: p, Addrs: addrs})
	cancel()
	elapsed := time.Since(start)

	evt := PunchEndEvt{Session: id, Role: role, Success: err == nil, Elapsed: elapsed}
	if err != nil {
		evt.Error = err.Error()
		s.log.Warnf("meshrelay: holepunch failed: peer %s, %s, took %s: %v", p, role, elapsed, err)
	} else {
		s.host.ConnManager().Protect(p, p2p.ProtectTag)
		s.log.Infof("meshrelay: holepunch SUCCESS: peer %s, %s, took %s", p, role, elapsed)
	}
	s.trace(p, evt)
	return err
}

// peerKey is the ed25519 key the ID is made of.
func peerKey(id p2p.PeerID) (wire.Key, error) {
	pub := p2p.FromIDToPubKey(id)
	if len(pub) != wire.KeyLen {
		return wire.Key{}, ErrKeyType
	}
	return wire.Key(pub), nil
}

func randDuration(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	return rand.N(limit)
}

func jitter(d time.Duration, share float64) time.Duration {
	spread := time.Duration(float64(d) * share)
	if spread <= 0 {
		return d
	}
	return d - spread + rand.N(2*spread)
}
