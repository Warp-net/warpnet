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

package middleware

import (
	"errors"
	"testing"

	"github.com/Warp-net/warpnet/core/ratelimit"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type stubWalletSwitch struct {
	settings domain.WalletSettings
	err      error
}

func (s stubWalletSwitch) GetWalletSettings() (domain.WalletSettings, error) {
	return s.settings, s.err
}

func callWallet(t *testing.T, wallet WalletSwitch, route string) (bool, error) {
	t.Helper()

	ownNodeId, _ := newRemotePeer(t)
	mw := NewWarpMiddleware(ownNodeId, nil, wallet, ratelimit.NewStreamLimiter(ratelimit.Settings{}, nil))
	t.Cleanup(mw.Close)

	reached := false
	handler := mw.WalletMiddleware(func(_ []byte, _ warpnet.WarpStream) (any, error) {
		reached = true
		return []byte(`["ok"]`), nil
	})

	client, server := stream.NewLoopbackStream(ownNodeId, ownNodeId, warpnet.WarpProtocolID(route))
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})

	_, err := handler(nil, server)
	return reached, err
}

func TestWalletMiddleware_RefusesWalletRoutesWhileOff(t *testing.T) {
	off := stubWalletSwitch{}

	if reached, err := callWallet(t, off, event.PRIVATE_POST_WALLET_SEND); reached || !errors.Is(err, ErrWalletOff) {
		t.Fatalf("own wallet route: reached = %v, err = %v", reached, err)
	}
	if reached, err := callWallet(t, off, event.PRIVATE_POST_SPONSORED_TWEET); reached || !errors.Is(err, ErrWalletOff) {
		t.Fatalf("selling a tweet: reached = %v, err = %v", reached, err)
	}
	if reached, err := callWallet(t, off, event.PUBLIC_GET_WALLET_ADDRESS); reached || !errors.Is(err, ErrPeerWalletOff) {
		t.Fatalf("a peer asking for the address: reached = %v, err = %v", reached, err)
	}
}

func TestWalletMiddleware_PassesWhenOnOrNotAWalletRoute(t *testing.T) {
	on := stubWalletSwitch{settings: domain.WalletSettings{Enabled: true}}

	if reached, err := callWallet(t, on, event.PRIVATE_POST_WALLET_SEND); !reached || err != nil {
		t.Fatalf("wallet on: reached = %v, err = %v", reached, err)
	}
	if reached, err := callWallet(t, stubWalletSwitch{}, event.PUBLIC_POST_SPONSORED_ORDER); !reached || err != nil {
		t.Fatalf("confirming a paid order: reached = %v, err = %v", reached, err)
	}
	if reached, err := callWallet(t, nil, event.PRIVATE_POST_WALLET_SEND); !reached || err != nil {
		t.Fatalf("a node without a wallet switch: reached = %v, err = %v", reached, err)
	}
}

func TestWalletMiddleware_RefusesWhenSettingsCannotBeRead(t *testing.T) {
	broken := stubWalletSwitch{settings: domain.WalletSettings{Enabled: true}, err: errors.New("db closed")}

	if reached, err := callWallet(t, broken, event.PRIVATE_GET_WALLET); reached || err == nil {
		t.Fatalf("reached = %v, err = %v", reached, err)
	}
}
