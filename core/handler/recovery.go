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
	"strings"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	log "github.com/sirupsen/logrus"
)

type RecoveryPhraseGetter interface {
	GetRecoveryPhrase(login, password string) (string, error)
	ListNodePrivateKeys() []ed25519.PrivateKey
	DeriveNodePrivateKey() (ed25519.PrivateKey, error)
	IsOldNodeId(login, password string) (bool, error)
}

func StreamGetRecoveryPhraseHandler(authRepo RecoveryPhraseGetter) warpnet.WarpHandlerFunc {
	return func(buf []byte, _ warpnet.WarpStream) (any, error) {
		var ev event.GetRecoveryPhraseEvent
		if err := json.Unmarshal(buf, &ev); err != nil {
			return nil, err
		}
		password := strings.TrimSpace(ev.Password)
		if ev.Login == "" || password == "" {
			return nil, warpnet.WarpError("recovery phrase: empty login or password")
		}
		phrase, err := authRepo.GetRecoveryPhrase(ev.Login, password)
		if err != nil {
			log.Errorf("recovery phrase: %v", err)
			return nil, err
		}
		// an account older than the phrase keeps the node private key of its login and password
		phraseKey, err := authRepo.DeriveNodePrivateKey()
		if err != nil {
			return nil, err
		}
		isOldNodeId, err := authRepo.IsOldNodeId(ev.Login, password)
		if err != nil {
			return nil, err
		}
		return event.RecoveryPhraseResponse{
			Phrase:              phrase,
			IsOnlyForThisDevice: !phraseKey.Equal(authRepo.ListNodePrivateKeys()[0]),
			IsOldNodeId:         isOldNodeId,
		}, nil
	}
}
