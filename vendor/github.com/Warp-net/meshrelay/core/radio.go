// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package core holds what the other meshrelay packages share: the Radio
// contract, the packet limits and the logger. It imports no other meshrelay
// package, so radio drivers and the codec do not depend on the service.
package core

import (
	"context"
	"time"
)

const (
	// BroadcastAddr is the Meshtastic destination of a broadcast.
	BroadcastAddr uint32 = 0xffffffff

	// MaxBroadcast is DATA_PAYLOAD_LEN of the Meshtastic firmware.
	MaxBroadcast = 233
	// MaxDirect leaves room for MESHTASTIC_PKC_OVERHEAD and a safety margin.
	MaxDirect = 219
)

// Radio is a Meshtastic board as the member node sees it: a network card that
// carries short datagrams to other boards. The radio package implements it
// over USB serial or TCP, the memradio package in memory.
type Radio interface {
	// Send delivers payload to one board as a direct message with want_ack.
	Send(ctx context.Context, to uint32, payload []byte) error
	// Broadcast sends payload to everyone on the channel. hops 0 keeps the
	// hop limit configured on the board.
	Broadcast(ctx context.Context, channel uint32, hops uint32, payload []byte) error
	// Receive yields the packets of this application. The channel closes
	// when the radio is closed or lost.
	Receive() <-chan RadioPacket
	OwnNodeNum() uint32
	// ChannelUtilization is the share of airtime in use, in percent, as the
	// board reports it; 0 when unknown.
	ChannelUtilization() float32
	Close() error
}

type RadioPacket struct {
	From    uint32
	To      uint32
	Channel uint32
	// Hops is hop_start - hop_limit, or -1 when the firmware does not say.
	Hops     int
	Payload  []byte
	Received time.Time
}

func (p RadioPacket) IsBroadcast() bool {
	return p.To == BroadcastAddr
}
