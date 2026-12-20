// Copyright 2026 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

// The echo test of the Teredo sequential port-symmetric
// NAT extension (RFC 6081 §3.4 and §5.5). From one fresh local port, send in
// order: a request to the first server, the punch packet to the peer, a
// request to the second server. A sequential NAT hands out the three mappings
// in a row, so the one towards the peer lies between the two the servers
// report: floor((Lower + Upper) / 2). The peer then sends to that port.
//
// The RFC text reads "(Upper+Upper)/2"; its example, 1200 and 1202 giving
// 1201, shows the intended formula. Any two distinct reflectors work as the
// primary and secondary server.

package methods

import (
	"context"
	"errors"

	"github.com/Warp-net/libp2p-nat-predict"
)

// EchoTestMaxAttempts is the RFC's limit: on failure a second echo test, then a
// plain indirect bubble.
const EchoTestMaxAttempts = 2

var ErrNotSequential = errors.New("echotest: the servers saw the same port: the NAT is not port-symmetric")

// EchoTestResult is one echo test.
type EchoTestResult struct {
	Lower, Upper natpredict.Observation
	Predicted    int
	// Gap is Upper − Lower; 2 means no other mapping came in between.
	Gap int
}

// EchoTestPredict is the port between lower and upper on the ring of ports.
func EchoTestPredict(lower, upper int, rng natpredict.PortRange) int {
	return rng.Add(lower, rng.Delta(lower, upper)/2)
}

// EchoTest opens a fresh socket, probes primary, lets punch send the packet to
// the peer from the same socket, probes secondary and predicts the port the
// punch got.
func EchoTest(
	ctx context.Context,
	open natpredict.Opener,
	primary, secondary string,
	punch func(ctx context.Context, s natpredict.Socket) error,
) (EchoTestResult, error) {
	s, err := open(ctx, 0)
	if err != nil {
		return EchoTestResult{}, err
	}
	defer func() { _ = s.Close() }()

	lower, err := s.Probe(ctx, primary)
	if err != nil {
		return EchoTestResult{}, err
	}
	if err := punch(ctx, s); err != nil {
		return EchoTestResult{}, err
	}
	upper, err := s.Probe(ctx, secondary)
	if err != nil {
		return EchoTestResult{}, err
	}
	rng := natpredict.DefaultRange
	gap := rng.Delta(lower.ExtPort, upper.ExtPort)
	if gap == 0 {
		return EchoTestResult{Lower: lower, Upper: upper}, ErrNotSequential
	}
	return EchoTestResult{Lower: lower, Upper: upper, Predicted: EchoTestPredict(lower.ExtPort, upper.ExtPort, rng), Gap: gap}, nil
}
