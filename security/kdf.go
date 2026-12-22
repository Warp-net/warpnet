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

package security

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/sha512"
	"strings"
)

const (
	identityKeyContext = "warpnet/kdf/v1/identity-key"
	databaseKeyContext = "warpnet/kdf/v1/database-key"
	walletSeedContext  = "warpnet/kdf/v1/wallet-seed"

	rootKeyContext    = "warpnet/kdf/v2/root-key"
	storeKeyContext   = "warpnet/kdf/v2/store-key"
	userIdContext     = "warpnet/kdf/v2/user-id"
	storeKeySize      = 32
	userIdEntropySize = 10
)

func DeriveIdentityKey(username, password, network string) (ed25519.PrivateKey, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	seed := deriveKey([]byte(password), derivationSalt(identityKeyContext, network, username))
	defer Wipe(seed)

	return GenerateKeyFromSeed(seed)
}

func DeriveDatabaseKey(username, password string) ([]byte, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	return deriveKey([]byte(password), derivationSalt(databaseKeyContext, username)), nil
}

func DeriveWalletSeed(identityKey ed25519.PrivateKey, network, username string) []byte {
	return deriveKey(identityKey, derivationSalt(walletSeedContext, network, username))
}

func DeriveRootKey(seed []byte) (ed25519.PrivateKey, error) {
	if len(seed) == 0 {
		return nil, ErrEmptySeed
	}
	keySeed, err := hkdf.Key(sha512.New, seed, nil, rootKeyContext, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	defer Wipe(keySeed)

	return ed25519.NewKeyFromSeed(keySeed), nil
}

func DeriveStoreKey(seed []byte) ([]byte, error) {
	if len(seed) == 0 {
		return nil, ErrEmptySeed
	}
	return hkdf.Key(sha512.New, seed, nil, storeKeyContext, storeKeySize)
}

func DeriveUserIdEntropy(rootKey ed25519.PublicKey) []byte {
	sum := sha256.Sum256(append([]byte(userIdContext), rootKey...))
	return sum[:userIdEntropySize]
}

func derivationSalt(parts ...string) []byte {
	return ConvertToSHA256([]byte(strings.Join(parts, "\x00")))
}
