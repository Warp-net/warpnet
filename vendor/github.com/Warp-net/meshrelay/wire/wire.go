// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package wire is the binary codec of the messages member nodes exchange over
// Meshtastic. Every message fits one Meshtastic packet: broadcasts carry up to
// core.MaxBroadcast bytes, direct messages up to core.MaxDirect (PKC adds its
// own overhead). Only PUNCH_* messages carry IP addresses, and only they are
// signed: the ed25519 key of the member node signs the body together with the
// radio node number of the recipient. Keys, peer IDs and addresses are plain
// bytes here; libp2p types stay with the caller.
package wire

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/Warp-net/meshrelay/core"
)

const (
	// Version is the protocol version carried in the high nibble of byte 1.
	Version byte = 1

	SessionIDLen = 8
	KeyHashLen   = 8
	KeyLen       = ed25519.PublicKeySize
	SigLen       = 64
	MaxAddrs     = 2

	headerLen  = 2
	maxAddrLen = 32
	maxPeerLen = 64
)

type Type byte

const (
	TypeHello Type = iota + 1
	TypeWhoHas
	TypePunchReq
	TypePunchAck
	TypePunchNack
)

func (t Type) String() string {
	switch t {
	case TypeHello:
		return "HELLO"
	case TypeWhoHas:
		return "WHO_HAS"
	case TypePunchReq:
		return "PUNCH_REQ"
	case TypePunchAck:
		return "PUNCH_ACK"
	case TypePunchNack:
		return "PUNCH_NACK"
	}
	return fmt.Sprintf("TYPE(%d)", byte(t))
}

// Reason explains a PUNCH_NACK.
type Reason byte

const (
	ReasonUnknown  Reason = iota
	ReasonNoAddr          // the responder does not know its public address yet
	ReasonBusy            // too many sessions
	ReasonRefused         // the initiator is refused or blocked
	ReasonClock           // start time is out of the clock tolerance
	ReasonBadAddr         // the initiator sent no usable address
	ReasonConflict        // both sides started a session, the other one wins
)

func (r Reason) String() string {
	switch r {
	case ReasonNoAddr:
		return "no public address"
	case ReasonBusy:
		return "busy"
	case ReasonRefused:
		return "refused"
	case ReasonClock:
		return "clock out of tolerance"
	case ReasonBadAddr:
		return "bad address"
	case ReasonConflict:
		return "session conflict"
	}
	return "unknown"
}

// Error is a string error, so errors can be constants.
type Error string

func (e Error) Error() string {
	return string(e)
}

const (
	// ErrForeign marks payloads of other applications sharing the port.
	ErrForeign     Error = "wire: foreign payload"
	ErrVersion     Error = "wire: unsupported version"
	ErrMalformed   Error = "wire: malformed message"
	ErrTooLarge    Error = "wire: message too large"
	ErrSignature   Error = "wire: bad signature"
	ErrKeyType     Error = "wire: only ed25519 keys are supported"
	ErrTooManyAddr Error = "wire: too many addresses"
)

type SessionID [SessionIDLen]byte

func (s SessionID) String() string { return fmt.Sprintf("%x", s[:]) }

// Key is a raw ed25519 public key.
type Key [KeyLen]byte

type KeyHash [KeyHashLen]byte

// HashKey is the short key hash WHO_HAS carries: the first bytes of SHA-256.
func HashKey(k Key) KeyHash {
	sum := sha256.Sum256(k[:])
	var h KeyHash
	copy(h[:], sum[:])
	return h
}

type Message interface {
	Type() Type
}

// Hello announces a Warpnet node: just its ed25519 key, no signature, no time.
type Hello struct {
	Key Key
}

// WhoHas looks for the node whose key hashes to Hash.
type WhoHas struct {
	Hash KeyHash
}

// PunchReq asks the recipient to dial the initiator at At. Peer holds the
// bytes of the initiator's peer ID, each of Addrs the bytes of a multiaddr;
// the codec only carries them.
type PunchReq struct {
	Session SessionID
	Peer    string
	Addrs   [][]byte
	At      time.Time

	signed, sig []byte
}

// PunchAck agrees to dial at At, which may differ from the requested one.
type PunchAck struct {
	Session SessionID
	Addrs   [][]byte
	At      time.Time

	signed, sig []byte
}

// PunchNack refuses the session.
type PunchNack struct {
	Session SessionID
	Reason  Reason

	signed, sig []byte
}

func (*Hello) Type() Type     { return TypeHello }
func (*WhoHas) Type() Type    { return TypeWhoHas }
func (*PunchReq) Type() Type  { return TypePunchReq }
func (*PunchAck) Type() Type  { return TypePunchAck }
func (*PunchNack) Type() Type { return TypePunchNack }

// Codec binds messages to one service name: the name picks the tag byte that
// opens every message and goes into the signed data, so networks with
// different names ignore each other.
type Codec struct {
	tag    byte
	domain []byte
}

func NewCodec(serviceName string) Codec {
	sum := sha256.Sum256([]byte("meshrelay/" + serviceName))
	tag := sum[0]
	if tag == 0 {
		tag = 1
	}
	return Codec{tag: tag, domain: []byte("meshrelay/v1/" + serviceName)}
}

func (c Codec) header(t Type) []byte {
	return []byte{c.tag, Version<<4 | byte(t)}
}

func (c Codec) MarshalHello(m *Hello) []byte {
	return append(c.header(TypeHello), m.Key[:]...)
}

func (c Codec) MarshalWhoHas(m *WhoHas) []byte {
	return append(c.header(TypeWhoHas), m.Hash[:]...)
}

// SignPunchReq encodes and signs m for the radio node recipient.
func (c Codec) SignPunchReq(m *PunchReq, key ed25519.PrivateKey, recipient uint32) ([]byte, error) {
	if len(m.Peer) == 0 || len(m.Peer) > maxPeerLen {
		return nil, ErrMalformed
	}
	b := c.header(TypePunchReq)
	b = append(b, m.Session[:]...)
	b = append(b, byte(len(m.Peer)))
	b = append(b, m.Peer...)
	b, err := appendAddrs(b, m.Addrs)
	if err != nil {
		return nil, err
	}
	b = binary.BigEndian.AppendUint64(b, uint64(m.At.UnixMilli()))
	return c.sign(b, key, recipient, core.MaxDirect)
}

func (c Codec) SignPunchAck(m *PunchAck, key ed25519.PrivateKey, recipient uint32) ([]byte, error) {
	b := c.header(TypePunchAck)
	b = append(b, m.Session[:]...)
	b, err := appendAddrs(b, m.Addrs)
	if err != nil {
		return nil, err
	}
	b = binary.BigEndian.AppendUint64(b, uint64(m.At.UnixMilli()))
	return c.sign(b, key, recipient, core.MaxDirect)
}

func (c Codec) SignPunchNack(m *PunchNack, key ed25519.PrivateKey, recipient uint32) ([]byte, error) {
	b := c.header(TypePunchNack)
	b = append(b, m.Session[:]...)
	b = append(b, byte(m.Reason))
	return c.sign(b, key, recipient, core.MaxDirect)
}

func (c Codec) sign(body []byte, key ed25519.PrivateKey, recipient uint32, limit int) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, ErrKeyType
	}
	if len(body)+SigLen > limit {
		return nil, ErrTooLarge
	}
	return append(body, ed25519.Sign(key, c.signedData(body, recipient))...), nil
}

func (c Codec) signedData(body []byte, recipient uint32) []byte {
	d := make([]byte, 0, len(c.domain)+4+len(body))
	d = append(d, c.domain...)
	d = binary.BigEndian.AppendUint32(d, recipient)
	return append(d, body...)
}

// Decode parses a payload. Signatures are not checked here: the caller knows
// the signer only after decoding, see Verify.
func (c Codec) Decode(b []byte) (Message, error) {
	if len(b) < headerLen || b[0] != c.tag {
		return nil, ErrForeign
	}
	if b[1]>>4 != Version {
		return nil, ErrVersion
	}
	r := reader{b: b[headerLen:]}
	switch Type(b[1] & 0x0f) {
	case TypeHello:
		m := &Hello{}
		copy(m.Key[:], r.take(KeyLen))
		if r.err != nil || r.left() != 0 {
			return nil, ErrMalformed
		}
		return m, nil

	case TypeWhoHas:
		m := &WhoHas{}
		copy(m.Hash[:], r.take(KeyHashLen))
		if r.err != nil || r.left() != 0 {
			return nil, ErrMalformed
		}
		return m, nil

	case TypePunchReq:
		m := &PunchReq{}
		copy(m.Session[:], r.take(SessionIDLen))
		m.Peer = string(r.take(int(r.byte())))
		if m.Peer == "" || len(m.Peer) > maxPeerLen {
			return nil, ErrMalformed
		}
		m.Addrs = r.addrs()
		m.At = r.time()
		m.signed, m.sig = r.split(b)
		return done(m, r.err)

	case TypePunchAck:
		m := &PunchAck{}
		copy(m.Session[:], r.take(SessionIDLen))
		m.Addrs = r.addrs()
		m.At = r.time()
		m.signed, m.sig = r.split(b)
		return done(m, r.err)

	case TypePunchNack:
		m := &PunchNack{}
		copy(m.Session[:], r.take(SessionIDLen))
		m.Reason = Reason(r.byte())
		m.signed, m.sig = r.split(b)
		return done(m, r.err)
	}
	return nil, ErrMalformed
}

// VerifyPunchReq checks the signature against signer, which the caller takes
// from the peer ID in m.Peer.
func (c Codec) VerifyPunchReq(m *PunchReq, signer Key, recipient uint32) error {
	return c.verify(signer, m.signed, m.sig, recipient)
}

func (c Codec) VerifyPunchAck(m *PunchAck, signer Key, recipient uint32) error {
	return c.verify(signer, m.signed, m.sig, recipient)
}

func (c Codec) VerifyPunchNack(m *PunchNack, signer Key, recipient uint32) error {
	return c.verify(signer, m.signed, m.sig, recipient)
}

func (c Codec) verify(signer Key, body, sig []byte, recipient uint32) error {
	if !ed25519.Verify(signer[:], c.signedData(body, recipient), sig) {
		return ErrSignature
	}
	return nil
}

func appendAddrs(b []byte, addrs [][]byte) ([]byte, error) {
	if len(addrs) > MaxAddrs {
		return nil, ErrTooManyAddr
	}
	b = append(b, byte(len(addrs)))
	for _, raw := range addrs {
		if len(raw) == 0 || len(raw) > maxAddrLen {
			return nil, ErrMalformed
		}
		b = append(b, byte(len(raw)))
		b = append(b, raw...)
	}
	return b, nil
}

type reader struct {
	b   []byte
	off int
	err error
}

func (r *reader) left() int { return len(r.b) - r.off }

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || r.left() < n {
		r.err = ErrMalformed
		return nil
	}
	v := r.b[r.off : r.off+n]
	r.off += n
	return v
}

func (r *reader) byte() byte {
	v := r.take(1)
	if v == nil {
		return 0
	}
	return v[0]
}

func (r *reader) time() time.Time {
	v := r.take(8)
	if v == nil {
		return time.Time{}
	}
	return time.UnixMilli(int64(binary.BigEndian.Uint64(v)))
}

func (r *reader) addrs() [][]byte {
	n := int(r.byte())
	if n > MaxAddrs {
		r.err = ErrTooManyAddr
		return nil
	}
	addrs := make([][]byte, 0, n)
	for range n {
		raw := r.take(int(r.byte()))
		if r.err != nil {
			return nil
		}
		if len(raw) == 0 || len(raw) > maxAddrLen {
			r.err = ErrMalformed
			return nil
		}
		addrs = append(addrs, bytes.Clone(raw))
	}
	return addrs
}

// split cuts the trailing signature off the full message.
func (r *reader) split(full []byte) (signed, sig []byte) {
	if r.err != nil {
		return nil, nil
	}
	if r.left() != SigLen {
		r.err = ErrMalformed
		return nil, nil
	}
	end := headerLen + r.off
	return bytes.Clone(full[:end]), bytes.Clone(full[end:])
}

func done(m Message, err error) (Message, error) {
	if err != nil {
		return nil, err
	}
	return m, nil
}
