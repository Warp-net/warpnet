// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package dcutr is the natpredict adapter for libp2p hole punching (DCUtR),
// and the one entry point of the library. A Service takes mappings, from its
// own probes, from identify or from the caller, weighs every method of
// package methods against them, and predicts the next external port; how
// the methods are weighed stays inside. Its address filter adds the prognosis
// to every DCUtR CONNECT.
package dcutr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Warp-net/libp2p-nat-predict"
	"github.com/Warp-net/libp2p-nat-predict/methods"
	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// DefaultProtocol advertises the feature: peers that speak it get every wave
// and the spray, and can read our prognosis.
const DefaultProtocol protocol.ID = "/natpredict/1.0.0"

const (
	probeCount     = 8
	probeSpare     = 3
	probeSpacing   = 200 * time.Millisecond
	logInterval    = 10 * time.Minute
	streamTimeout  = 5 * time.Second
	messageMaxSize = 4096
	messagePorts   = 8
	// udpTrust is how much of the UDP posterior the TCP prior takes: a NAT
	// often, not always, runs one allocator for both protocols.
	udpTrust = 0.7

	labelTransport = "transport"
	labelWhat      = "what"
)

var (
	errTransport = errors.New("natpredict: unknown transport")
	errNoProber  = errors.New("natpredict: the service has no prober")
)

type Config struct {
	Protocol      protocol.ID  // DefaultProtocol if empty
	Logger        *slog.Logger // slog.Default() if nil
	SprayBudget   int
	ProbeInterval time.Duration // between Mainline probe series, 0 turns active probes off
	ListenPort    int           // TCP port the hole punch dials from
	// ProbeGap is the least time between two probe series, ProbeNow
	// included; 10 s if 0.
	ProbeGap time.Duration
	// FetchRate and FetchBurst limit how often one peer reads the prognosis
	// over the protocol: once a second, 3 at once if 0.
	FetchRate  float64
	FetchBurst int
	// CandidateBudget caps the predicted ports all CONNECTs carry in a
	// minute; 512 if 0. Past it the punch stays on the relay.
	CandidateBudget int
}

type Host interface {
	ID() peer.ID
	Peerstore() peerstore.Peerstore
	EventBus() event.Bus
	SetStreamHandler(pid protocol.ID, handler network.StreamHandler)
	RemoveStreamHandler(pid protocol.ID)
}

// Prober is the UDP socket the service probes from, such as a Mainline DHT
// node: it reports the mapping of one probe and picks destinations it has
// not talked to, so that every probe makes a new mapping.
type Prober interface {
	natpredict.Sampler
	ProbeTargets(ctx context.Context, n int) ([]string, error)
}

// Transport is the protocol a mapping was made for. NATs keep a port pool
// per protocol, so the service keeps a model per protocol; the UDP class is
// lent to the TCP model as its prior.
type Transport string

const (
	UDP Transport = "udp"
	TCP Transport = "tcp"
)

// Message is the prognosis a peer reads over the protocol.
type Message struct {
	Candidates   []natpredict.Candidate `json:"candidates"`
	Class        natpredict.Class       `json:"class"`
	ObservedAtNs int64                  `json:"observed_at_ns"`
	IP           string                 `json:"ip,omitempty"`
}

// Service is the library: it takes mappings, weighs the methods against
// them and predicts the next port; Run wires it into a libp2p node.
type Service interface {
	// AddrFilter goes into holepunch.WithAddrFilter: it adds the prognosis
	// ports to every CONNECT.
	AddrFilter() holepunch.AddrFilter
	// Tracer goes into holepunch.WithTracer: it passes every event on to
	// next and counts punches that failed with a prognosis.
	Tracer(next holepunch.EventTracer) holepunch.EventTracer
	// Run starts the probes, the identify feed and the protocol on h.
	Run(h Host) error
	Close()
	// Observe takes one mapping the caller saw itself.
	Observe(ctx context.Context, tr Transport, o natpredict.Observation) error
	// ProbeNow runs one probe series right away, as before a punch.
	ProbeNow(ctx context.Context) (sent, answered int, err error)
	// Prognosis ranks the k most likely external ports of a mapping made at
	// at from localPort towards a destination the NAT has not seen, with the
	// allocator class and the probability the list holds the port.
	Prognosis(tr Transport, at time.Time, localPort, k int) natpredict.Prognosis
	Metrics() *Metrics
}

type service struct {
	ctx     context.Context
	cancel  context.CancelFunc
	cfg     Config
	prober  Prober
	udp     *engine
	tcp     *engine
	filter  *filter
	metrics *Metrics
	limits  *limits

	mx   sync.Mutex
	host Host
	sub  event.Subscription
}

// New is a Service; prober may be nil, then identify and Observe feed it.
func New(ctx context.Context, cfg Config, prober Prober) Service {
	if cfg.Protocol == "" {
		cfg.Protocol = DefaultProtocol
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &service{ctx: ctx, cancel: cancel, cfg: cfg, prober: prober, metrics: &Metrics{}}
	s.limits = newLimits(cfg, s.metrics)
	s.udp = newEngine(s.options(UDP))
	s.tcp = newEngine(s.options(TCP))
	s.filter = newFilter(s.tcp, filterConfig{
		Planner:  methods.NewWaves(cfg.SprayBudget),
		Port:     func() int { return cfg.ListenPort },
		Supports: s.supports,
		Metrics:  s.metrics,
		Allow:    s.limits.allowPorts,
	})
	return s
}

func (s *service) options(tr Transport) engineOptions {
	transport := string(tr)
	return engineOptions{
		OnEvaluate: func(e evaluation) {
			s.metrics.hit(e.Rank, "source", "observation", labelTransport, transport)
		},
		OnClass: func(c natpredict.Class) {
			s.metrics.inc(MetricClass, "class", string(c), labelTransport, transport)
			s.cfg.Logger.Info("natpredict: allocator class", "transport", transport, "class", c)
		},
		OnReset: func() {
			s.metrics.inc(MetricResets, labelTransport, transport)
			s.cfg.Logger.Info("natpredict: mappings broke the pattern, relearning", "transport", transport)
		},
	}
}

func (s *service) engine(tr Transport) (*engine, error) {
	switch tr {
	case UDP:
		return s.udp, nil
	case TCP:
		return s.tcp, nil
	default:
		return nil, errTransport
	}
}

func (s *service) Observe(ctx context.Context, tr Transport, o natpredict.Observation) error {
	e, err := s.engine(tr)
	if err != nil {
		return err
	}
	if err := e.Observe(ctx, o); err != nil {
		return err
	}
	s.metrics.inc(MetricObservations, labelTransport, string(tr))
	if tr == UDP {
		s.lendClass()
	}
	return nil
}

func (s *service) Prognosis(tr Transport, at time.Time, localPort, k int) natpredict.Prognosis {
	e, err := s.engine(tr)
	if err != nil {
		return natpredict.Prognosis{Class: natpredict.ClassUnknown}
	}
	return e.Prognosis(at, localPort, k)
}

func (s *service) ProbeNow(ctx context.Context) (int, int, error) {
	if s.prober == nil {
		return 0, 0, errNoProber
	}
	sent, answered, err := s.loop().once(ctx)
	s.onSeries(sent, answered, err)
	return sent, answered, err
}

func (s *service) loop() probeLoop {
	return probeLoop{
		Prober:   s.prober,
		Observer: s.udp,
		Count:    probeCount,
		Spare:    probeSpare,
		Interval: probeSpacing,
		Period:   s.cfg.ProbeInterval,
		OnSeries: s.onSeries,
		Allow:    func() bool { return s.limits.allowSeries(time.Now()) },
	}
}

func (s *service) AddrFilter() holepunch.AddrFilter {
	return s.filter
}

func (s *service) Tracer(next holepunch.EventTracer) holepunch.EventTracer {
	return tracer{next: next, filter: s.filter}
}

func (s *service) Metrics() *Metrics {
	return s.metrics
}

func (s *service) Run(h Host) error {
	sub, err := h.EventBus().Subscribe(new(event.EvtPeerIdentificationCompleted))
	if err != nil {
		return fmt.Errorf("natpredict: subscribe to identify: %w", err)
	}
	s.mx.Lock()
	s.host, s.sub = h, sub
	s.mx.Unlock()
	h.SetStreamHandler(s.cfg.Protocol, s.handleStream)

	go s.readIdentify(sub)
	if s.prober != nil && s.cfg.ProbeInterval > 0 {
		go s.loop().run(s.ctx)
	}
	go s.logMetrics()
	s.cfg.Logger.Info("natpredict: started", "spray_budget", s.cfg.SprayBudget, "probe_interval", s.cfg.ProbeInterval)
	return nil
}

func (s *service) Close() {
	if s == nil {
		return
	}
	s.cancel()
	s.mx.Lock()
	defer s.mx.Unlock()
	if s.host != nil {
		s.host.RemoveStreamHandler(s.cfg.Protocol)
	}
	if s.sub != nil {
		_ = s.sub.Close()
	}
}

func (s *service) onSeries(sent, answered int, err error) {
	s.metrics.add(MetricProbePackets, sent)
	s.metrics.add(MetricObservations, answered, labelTransport, string(UDP))
	if err != nil {
		s.cfg.Logger.Debug("natpredict: probe series", "err", err)
		return
	}
	s.cfg.Logger.Debug("natpredict: probe series", "answered", answered, "sent", sent, "udp_class", s.udp.Class())
	s.lendClass()
}

// lendClass lends the UDP class to the TCP model as its prior.
func (s *service) lendClass() {
	if s.udp.Class() == natpredict.ClassUnknown {
		return
	}
	_, prior := defaultMethods(natpredict.DefaultRange)
	for c, w := range s.udp.ClassWeights() {
		prior[c] = (1-udpTrust)*prior[c] + udpTrust*w
	}
	s.tcp.SetPrior(prior)
}

func (s *service) readIdentify(sub event.Subscription) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case e, ok := <-sub.Out():
			if !ok {
				return
			}
			if evt, ok := e.(event.EvtPeerIdentificationCompleted); ok {
				s.observeTCP(evt)
			}
		}
	}
}

// observeTCP takes the address a peer saw an outbound connection from the
// listen port at: the mapping our NAT made for it. A direct connection to a
// peer we just punched to also scores the prognosis we sent.
func (s *service) observeTCP(evt event.EvtPeerIdentificationCompleted) {
	c := evt.Conn
	if c == nil || evt.ObservedAddr == nil || c.Stat().Limited || isRelay(c.RemoteMultiaddr()) {
		return
	}
	ext, ok := tcp4(evt.ObservedAddr)
	if !ok || !manet.IsPublicAddr(evt.ObservedAddr) {
		return
	}
	s.filter.confirm(evt.Peer, int(ext.Port()))
	local, ok := tcp4(c.LocalMultiaddr())
	remote, rok := tcp4(c.RemoteMultiaddr())
	if !ok || !rok || c.Stat().Direction != network.DirOutbound || int(local.Port()) != s.cfg.ListenPort {
		return
	}
	err := s.tcp.Observe(s.ctx, natpredict.Observation{
		Time:      c.Stat().Opened,
		LocalPort: int(local.Port()),
		Dest:      remote.String(),
		ExtIP:     ext.Addr(),
		ExtPort:   int(ext.Port()),
	})
	if err == nil {
		s.metrics.inc(MetricObservations, labelTransport, "tcp")
	}
}

func (s *service) supports(p peer.ID) bool {
	s.mx.Lock()
	h := s.host
	s.mx.Unlock()
	if h == nil {
		return false
	}
	protos, err := h.Peerstore().SupportsProtocols(p, s.cfg.Protocol)
	return err == nil && len(protos) > 0
}

func (s *service) message() Message {
	f := s.tcp.Prognosis(time.Now(), s.cfg.ListenPort, messagePorts)
	m := Message{Candidates: f.Candidates, Class: f.Class}
	if !f.ObservedAt.IsZero() {
		m.ObservedAtNs = f.ObservedAt.UnixNano()
	}
	if f.ExtIP.IsValid() {
		m.IP = f.ExtIP.String()
	}
	return m
}

func (s *service) handleStream(str network.Stream) {
	if !s.limits.allowFetch(str.Conn().RemotePeer(), time.Now()) {
		_ = str.Reset()
		return
	}
	defer func() { _ = str.Close() }()
	_ = str.SetDeadline(time.Now().Add(streamTimeout))
	if err := json.NewEncoder(str).Encode(s.message()); err != nil {
		_ = str.Reset()
	}
}

// Fetch reads the prognosis of a peer that speaks proto.
func Fetch(ctx context.Context, h interface {
	NewStream(context.Context, peer.ID, ...protocol.ID) (network.Stream, error)
}, p peer.ID, proto protocol.ID) (Message, error) {
	ctx = network.WithAllowLimitedConn(ctx, "natpredict")
	str, err := h.NewStream(ctx, p, proto)
	if err != nil {
		return Message{}, err
	}
	defer func() { _ = str.Close() }()
	_ = str.SetDeadline(time.Now().Add(streamTimeout))
	var m Message
	if err := json.NewDecoder(io.LimitReader(str, messageMaxSize)).Decode(&m); err != nil {
		return Message{}, err
	}
	return m, nil
}

func (s *service) logMetrics() {
	ticker := time.NewTicker(logInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if line := s.metrics.String(); line != "" {
				s.cfg.Logger.Info("natpredict: metrics", "counters", line)
			}
		}
	}
}

type tracer struct {
	next   holepunch.EventTracer
	filter *filter
}

func (t tracer) Trace(evt *holepunch.Event) {
	if t.next != nil {
		t.next.Trace(evt)
	}
	if evt == nil {
		return
	}
	if e, ok := evt.Evt.(*holepunch.EndHolePunchEvt); ok && !e.Success {
		t.filter.failed(evt.Remote)
	}
}

func tcp4(a ma.Multiaddr) (netip.AddrPort, bool) {
	na, err := manet.ToNetAddr(a)
	if err != nil {
		return netip.AddrPort{}, false
	}
	ta, ok := na.(*net.TCPAddr)
	if !ok {
		return netip.AddrPort{}, false
	}
	ap := ta.AddrPort()
	if !ap.Addr().Unmap().Is4() {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true
}

func isRelay(a ma.Multiaddr) bool {
	_, err := a.ValueForProtocol(ma.P_CIRCUIT)
	return err == nil
}
