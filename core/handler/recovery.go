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

package handler

import (
	"crypto/ed25519"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	log "github.com/sirupsen/logrus"
)

type RecoveryPhraseStorer interface {
	NewRecoveryPhrase() (phrase string, rootKey ed25519.PublicKey, err error)
	DeleteRecoveryPhrase() error
	IsRecoveryPhraseSet() (bool, error)
}

func StreamGetRecoverySettingsHandler(authRepo RecoveryPhraseStorer) warpnet.WarpHandlerFunc {
	return func(_ []byte, _ warpnet.WarpStream) (any, error) {
		isSet, err := authRepo.IsRecoveryPhraseSet()
		if err != nil {
			return nil, err
		}
		return event.GetRecoverySettingsResponse{IsEnabled: isSet}, nil
	}
}

func StreamNewRecoveryPhraseHandler(authRepo RecoveryPhraseStorer) warpnet.WarpHandlerFunc {
	return func(_ []byte, _ warpnet.WarpStream) (any, error) {
		phrase, _, err := authRepo.NewRecoveryPhrase()
		if err != nil {
			log.Errorf("recovery phrase: %v", err)
			return nil, err
		}
		return event.RecoveryPhraseResponse{Phrase: phrase}, nil
	}
}

func StreamDeleteRecoveryPhraseHandler(authRepo RecoveryPhraseStorer) warpnet.WarpHandlerFunc {
	return func(_ []byte, _ warpnet.WarpStream) (any, error) {
		if err := authRepo.DeleteRecoveryPhrase(); err != nil {
			log.Errorf("delete recovery phrase: %v", err)
			return nil, err
		}
		return event.Accepted, nil
	}
}
