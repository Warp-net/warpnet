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
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
)

type WalletSwitch interface {
	GetWalletSettings() (domain.WalletSettings, error)
}

var walletRoutes = map[warpnet.WarpProtocolID]middlewareError{
	event.PRIVATE_GET_WALLET:           ErrWalletOff,
	event.PRIVATE_GET_WALLET_ADDRESS:   ErrWalletOff,
	event.PRIVATE_GET_WALLET_HISTORY:   ErrWalletOff,
	event.PRIVATE_GET_WALLET_KEY:       ErrWalletOff,
	event.PRIVATE_GET_WALLET_CONTACTS:  ErrWalletOff,
	event.PRIVATE_POST_WALLET_SEND:     ErrWalletOff,
	event.PRIVATE_POST_WALLET_STAKE:    ErrWalletOff,
	event.PRIVATE_POST_WALLET_UNSTAKE:  ErrWalletOff,
	event.PRIVATE_POST_WALLET_WITHDRAW: ErrWalletOff,
	event.PRIVATE_POST_SPONSORED_TWEET: ErrWalletOff,
	event.PRIVATE_POST_SPONSORED_ORDER: ErrWalletOff,
	event.PRIVATE_GET_SPONSORED_QUOTE:  ErrWalletOff,
	event.PUBLIC_GET_WALLET_ADDRESS:    ErrPeerWalletOff,
}

func (p *WarpMiddleware) WalletMiddleware(next warpnet.WarpHandlerFunc) warpnet.WarpHandlerFunc {
	return func(data []byte, s warpnet.WarpStream) (any, error) {
		refusal, isWalletRoute := walletRoutes[s.Protocol()]
		if !isWalletRoute || p.wallet == nil {
			return next(data, s)
		}
		settings, err := p.wallet.GetWalletSettings()
		if err != nil {
			return nil, err
		}
		if !settings.Enabled {
			return nil, refusal
		}
		return next(data, s)
	}
}
