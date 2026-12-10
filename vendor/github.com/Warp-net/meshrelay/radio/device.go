// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package radio connects a member node to a Meshtastic board running stock
// firmware, over USB serial or TCP 4403, and implements core.Radio. The
// board is only a network card here: the protocol lives in the member node.
package radio

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mpb "buf.build/gen/go/meshtastic/protobufs/protocolbuffers/go/meshtastic"
	"github.com/Warp-net/meshrelay/core"
	"go.bug.st/serial"
	"google.golang.org/protobuf/proto"
)

const (
	DefaultTCPPort  = 4403
	DefaultBaudRate = 115200
	// DefaultPortNum is PRIVATE_APP, the port Meshtastic leaves for
	// development.
	DefaultPortNum = uint32(mpb.PortNum_PRIVATE_APP)

	defaultHopLimit   = 3
	configTimeout     = 30 * time.Second
	heartbeatInterval = 5 * time.Minute
	packetQueue       = 64
	wakeBytes         = 32
)

// Error is a string error, so errors can be constants.
type Error string

func (e Error) Error() string {
	return string(e)
}

const (
	// ErrNoPublicKey keeps IP addresses off weak channel keys: without the
	// recipient's public key the firmware would encrypt a direct message
	// with the channel key instead of PKC.
	ErrNoPublicKey   Error = "radio: the board does not know the recipient's public key"
	ErrTooLarge      Error = "radio: payload too large"
	ErrClosed        Error = "radio: device closed"
	ErrChannel       Error = "radio: channel is not enabled on the board"
	ErrDestination   Error = "radio: bad destination"
	ErrConfigTimeout Error = "radio: the board did not send its configuration"
	ErrNoNodeNum     Error = "radio: the board did not report its node number"
)

type Option func(*Device)

func WithPortNum(n uint32) Option {
	return func(d *Device) { d.port = mpb.PortNum(n) }
}

// WithoutPKC allows direct messages to boards whose public key is unknown.
// They are then encrypted with the channel key: only for experiments.
func WithoutPKC() Option {
	return func(d *Device) { d.requirePKC = false }
}

// WithDirectChannel sets the channel index of direct messages sent without
// PKC.
func WithDirectChannel(index uint32) Option {
	return func(d *Device) { d.directChannel = index }
}

// WithLogger sets the logger; none is set by default.
func WithLogger(l core.Logger) Option {
	return func(d *Device) {
		if l != nil {
			d.log = l
		}
	}
}

type channelInfo struct {
	name string
	role mpb.Channel_Role
}

type Device struct {
	rwc     io.ReadWriteCloser
	fr      *frameReader
	writeMx sync.Mutex

	port          mpb.PortNum
	directChannel uint32
	requirePKC    bool
	log           core.Logger

	myNodeNum atomic.Uint32
	hopLimit  atomic.Uint32
	chUtil    atomic.Uint32 // float32 bits

	mx       sync.RWMutex
	keys     map[uint32][]byte
	channels map[uint32]channelInfo

	packets     chan core.RadioPacket
	configNonce atomic.Uint32
	configured  chan struct{}
	configOnce  sync.Once
	readErr     error

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
}

var _ core.Radio = (*Device)(nil)

// Dial opens the board at device: a serial port such as /dev/ttyUSB0 or COM3,
// or tcp://host[:port] for a board on Wi-Fi.
func Dial(ctx context.Context, device string, opts ...Option) (*Device, error) {
	rwc, isSerial, err := open(ctx, device)
	if err != nil {
		return nil, err
	}
	return NewDevice(ctx, rwc, isSerial, opts...)
}

func open(ctx context.Context, device string) (io.ReadWriteCloser, bool, error) {
	if addr, ok := strings.CutPrefix(device, "tcp://"); ok {
		if _, _, err := net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(addr, fmt.Sprint(DefaultTCPPort))
		}
		var dialer net.Dialer
		c, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, false, fmt.Errorf("radio: dial %s: %w", addr, err)
		}
		return c, false, nil
	}
	p, err := serial.Open(device, &serial.Mode{BaudRate: DefaultBaudRate})
	if err != nil {
		return nil, false, fmt.Errorf("radio: open %s (is another Meshtastic client holding it?): %w", device, err)
	}
	return p, true, nil
}

// NewDevice speaks the stream API over rwc and waits for the board's
// configuration. wake sends the wake-up bytes a serial board expects. The
// device owns rwc and closes it on failure.
func NewDevice(ctx context.Context, rwc io.ReadWriteCloser, wake bool, opts ...Option) (*Device, error) {
	d := &Device{
		rwc:        rwc,
		port:       mpb.PortNum_PRIVATE_APP,
		requirePKC: true,
		log:        core.NopLogger{},
		keys:       make(map[uint32][]byte),
		channels:   make(map[uint32]channelInfo),
		packets:    make(chan core.RadioPacket, packetQueue),
		configured: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(d)
	}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	d.fr = newFrameReader(rwc, func(line string) {
		d.log.Debugf("radio: firmware: %s", line)
	})

	if wake {
		wakeUp := make([]byte, wakeBytes)
		for i := range wakeUp {
			wakeUp[i] = start2
		}
		if _, err := rwc.Write(wakeUp); err != nil {
			_ = rwc.Close()
			return nil, fmt.Errorf("radio: wake up: %w", err)
		}
		time.Sleep(100 * time.Millisecond)
	}

	d.wg.Add(1)
	go d.readLoop()

	if err := d.requestConfig(); err != nil {
		_ = d.Close()
		return nil, err
	}
	timer := time.NewTimer(configTimeout)
	defer timer.Stop()
	select {
	case <-d.configured:
	case <-timer.C:
		_ = d.Close()
		return nil, ErrConfigTimeout
	case <-ctx.Done():
		_ = d.Close()
		return nil, ctx.Err()
	case <-d.ctx.Done():
		_ = d.Close()
		return nil, fmt.Errorf("radio: connection lost during configuration: %w", d.readErr)
	}
	if d.OwnNodeNum() == 0 {
		_ = d.Close()
		return nil, ErrNoNodeNum
	}

	d.wg.Add(1)
	go d.heartbeatLoop()

	d.log.Infof("radio: connected: node !%08x, hop limit %d, channels %v",
		d.OwnNodeNum(), d.hopLimit.Load(), d.channelNames())
	return d, nil
}

func (d *Device) requestConfig() error {
	nonce := rand.Uint32() | 1
	d.configNonce.Store(nonce)
	return d.write(&mpb.ToRadio{PayloadVariant: &mpb.ToRadio_WantConfigId{WantConfigId: nonce}})
}

func (d *Device) Send(ctx context.Context, to uint32, payload []byte) error {
	if to == 0 || to == core.BroadcastAddr {
		return ErrDestination
	}
	if len(payload) > core.MaxDirect {
		return ErrTooLarge
	}
	pkt := d.packet(to, d.directChannel, d.defaultHops(), payload)
	pkt.WantAck = true
	if d.requirePKC {
		key, ok := d.publicKey(to)
		if !ok {
			return fmt.Errorf("%w: !%08x", ErrNoPublicKey, to)
		}
		// Ask for PKC explicitly: the firmware then fails the packet
		// instead of falling back to the channel key.
		pkt.PkiEncrypted = true
		pkt.PublicKey = key
	}
	return d.writePacket(ctx, pkt)
}

func (d *Device) Broadcast(ctx context.Context, channel uint32, hops uint32, payload []byte) error {
	if len(payload) > core.MaxBroadcast {
		return ErrTooLarge
	}
	d.mx.RLock()
	ch, ok := d.channels[channel]
	known := len(d.channels) > 0
	d.mx.RUnlock()
	if known && (!ok || ch.role == mpb.Channel_DISABLED) {
		return fmt.Errorf("%w: index %d", ErrChannel, channel)
	}
	if hops == 0 {
		hops = d.defaultHops()
	}
	return d.writePacket(ctx, d.packet(core.BroadcastAddr, channel, hops, payload))
}

func (d *Device) Receive() <-chan core.RadioPacket { return d.packets }

func (d *Device) OwnNodeNum() uint32 { return d.myNodeNum.Load() }

func (d *Device) ChannelUtilization() float32 {
	return math.Float32frombits(d.chUtil.Load())
}

// ChannelName reports the name of an enabled channel on the board.
func (d *Device) ChannelName(index uint32) (string, bool) {
	d.mx.RLock()
	defer d.mx.RUnlock()
	ch, ok := d.channels[index]
	if !ok || ch.role == mpb.Channel_DISABLED {
		return "", false
	}
	return ch.name, true
}

func (d *Device) Close() error {
	d.closeOnce.Do(func() {
		if d.ctx.Err() == nil {
			_ = d.write(&mpb.ToRadio{PayloadVariant: &mpb.ToRadio_Disconnect{Disconnect: true}})
		}
		d.cancel()
		_ = d.rwc.Close()
	})
	d.wg.Wait()
	return nil
}

func (d *Device) packet(to, channel, hops uint32, payload []byte) *mpb.MeshPacket {
	return &mpb.MeshPacket{
		To:       to,
		Channel:  channel,
		Id:       rand.Uint32() | 1,
		HopLimit: hops,
		PayloadVariant: &mpb.MeshPacket_Decoded{Decoded: &mpb.Data{
			Portnum: d.port,
			Payload: payload,
		}},
	}
}

func (d *Device) defaultHops() uint32 {
	if h := d.hopLimit.Load(); h > 0 {
		return h
	}
	return defaultHopLimit
}

func (d *Device) publicKey(node uint32) ([]byte, bool) {
	d.mx.RLock()
	defer d.mx.RUnlock()
	k, ok := d.keys[node]
	return k, ok
}

func (d *Device) channelNames() []string {
	d.mx.RLock()
	defer d.mx.RUnlock()
	var out []string
	for i := range uint32(8) {
		if ch, ok := d.channels[i]; ok && ch.role != mpb.Channel_DISABLED {
			out = append(out, fmt.Sprintf("%d:%s", i, ch.name))
		}
	}
	return out
}

func (d *Device) writePacket(ctx context.Context, pkt *mpb.MeshPacket) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return d.write(&mpb.ToRadio{PayloadVariant: &mpb.ToRadio_Packet{Packet: pkt}})
}

func (d *Device) write(msg *mpb.ToRadio) error {
	b, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	d.writeMx.Lock()
	defer d.writeMx.Unlock()
	if d.ctx.Err() != nil {
		return ErrClosed
	}
	return writeFrame(d.rwc, b)
}

func (d *Device) heartbeatLoop() {
	defer d.wg.Done()
	t := time.NewTicker(heartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
			if err := d.write(&mpb.ToRadio{PayloadVariant: &mpb.ToRadio_Heartbeat{Heartbeat: &mpb.Heartbeat{}}}); err != nil {
				d.log.Warnf("radio: heartbeat failed: %v", err)
			}
		}
	}
}

func (d *Device) readLoop() {
	defer d.wg.Done()
	defer close(d.packets)
	for {
		frame, err := d.fr.next()
		if err != nil {
			if d.ctx.Err() == nil {
				d.readErr = err
				d.log.Warnf("radio: connection lost: %v", err)
			}
			d.cancel()
			return
		}
		var fr mpb.FromRadio
		if err := proto.Unmarshal(frame, &fr); err != nil {
			d.log.Debugf("radio: bad frame: %v", err)
			continue
		}
		d.handle(&fr)
	}
}

func (d *Device) handle(fr *mpb.FromRadio) {
	switch v := fr.PayloadVariant.(type) {
	case *mpb.FromRadio_MyInfo:
		d.myNodeNum.Store(v.MyInfo.GetMyNodeNum())
	case *mpb.FromRadio_NodeInfo:
		ni := v.NodeInfo
		d.rememberKey(ni.GetNum(), ni.GetUser().GetPublicKey())
		if ni.GetNum() == d.OwnNodeNum() {
			d.rememberUtil(ni.GetDeviceMetrics())
		}
	case *mpb.FromRadio_Config:
		if lora := v.Config.GetLora(); lora != nil {
			d.hopLimit.Store(lora.GetHopLimit())
		}
	case *mpb.FromRadio_Channel:
		ch := v.Channel
		d.mx.Lock()
		d.channels[uint32(ch.GetIndex())] = channelInfo{name: ch.GetSettings().GetName(), role: ch.GetRole()}
		d.mx.Unlock()
	case *mpb.FromRadio_ConfigCompleteId:
		if v.ConfigCompleteId == d.configNonce.Load() {
			d.configOnce.Do(func() { close(d.configured) })
		}
	case *mpb.FromRadio_Rebooted:
		d.log.Warnf("radio: the board rebooted, asking for its configuration again")
		if err := d.requestConfig(); err != nil {
			d.log.Warnf("radio: config request failed: %v", err)
		}
	case *mpb.FromRadio_QueueStatus:
		if v.QueueStatus.GetRes() != 0 {
			d.log.Debugf("radio: queue status: res %d, free %d", v.QueueStatus.GetRes(), v.QueueStatus.GetFree())
		}
	case *mpb.FromRadio_Packet:
		d.handlePacket(v.Packet)
	}
}

func (d *Device) handlePacket(p *mpb.MeshPacket) {
	data := p.GetDecoded()
	if data == nil {
		return
	}
	switch data.GetPortnum() {
	case d.port:
		if p.GetFrom() == d.OwnNodeNum() {
			return
		}
		hops := -1
		if p.GetHopStart() > 0 {
			hops = int(p.GetHopStart()) - int(p.GetHopLimit())
		}
		pkt := core.RadioPacket{
			From:     p.GetFrom(),
			To:       p.GetTo(),
			Channel:  p.GetChannel(),
			Hops:     hops,
			Payload:  data.GetPayload(),
			Received: time.Now(),
		}
		select {
		case d.packets <- pkt:
		default:
			d.log.Warnf("radio: receive queue is full, packet from !%08x dropped", p.GetFrom())
		}

	case mpb.PortNum_NODEINFO_APP:
		var u mpb.User
		if proto.Unmarshal(data.GetPayload(), &u) == nil {
			d.rememberKey(p.GetFrom(), u.GetPublicKey())
		}

	case mpb.PortNum_TELEMETRY_APP:
		if p.GetFrom() != d.OwnNodeNum() {
			return
		}
		var t mpb.Telemetry
		if proto.Unmarshal(data.GetPayload(), &t) == nil {
			d.rememberUtil(t.GetDeviceMetrics())
		}

	case mpb.PortNum_ROUTING_APP:
		var r mpb.Routing
		if proto.Unmarshal(data.GetPayload(), &r) != nil {
			return
		}
		if reason := r.GetErrorReason(); reason != mpb.Routing_NONE {
			d.log.Infof("radio: delivery failed: packet %d, reason %s", data.GetRequestId(), reason)
		}
	}
}

func (d *Device) rememberKey(node uint32, key []byte) {
	if node == 0 || len(key) != 32 {
		return
	}
	d.mx.Lock()
	d.keys[node] = key
	d.mx.Unlock()
}

func (d *Device) rememberUtil(m *mpb.DeviceMetrics) {
	if m != nil && m.ChannelUtilization != nil {
		d.chUtil.Store(math.Float32bits(m.GetChannelUtilization()))
	}
}
