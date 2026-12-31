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
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

const (
	identityKeyContext    = "warpnet/kdf/v1/identity-key"
	databaseKeyContext    = "warpnet/kdf/v2/database-key"
	oldDatabaseKeyContext = "warpnet/kdf/v1/database-key"
	walletSeedContext     = "warpnet/kdf/v1/wallet-seed"
	nodePrivateKeyContext = "warpnet/kdf/v2/node-key"
)

func DeriveIdentityKey(username, password, network string) (ed25519.PrivateKey, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	seed := deriveKey([]byte(password), derivationSalt(identityKeyContext, network, username))
	defer Wipe(seed)

	return GenerateKeyFromSeed(seed)
}

// The NodeId is public and the login and password alone give it, so anyone can
// check a guess at home and only its price protects the account. It is about
// 0.85 s on a laptop and 5 s on a Raspberry Pi 4; more memory would be too much
// for the small servers nodes run on.
const (
	databaseKeyTime   = 32
	databaseKeyMemory = 128 * 1024
)

// DeriveDatabaseKey gives the store key of a login and password.
func DeriveDatabaseKey(username, password string) ([]byte, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	passes, memory := uint32(databaseKeyTime), uint32(databaseKeyMemory)
	if testing.Testing() {
		passes, memory = argonTime, argonMemory // tests derive hundreds of keys
	}
	salt := derivationSalt(databaseKeyContext, username)
	return argon2.IDKey([]byte(password), salt, passes, memory, argonThreads, keySize), nil
}

// DeriveOldDatabaseKey gives the store key accounts made before the price of a
// guess was raised. Such an account keeps it, and its NodeId with it, until its
// login and password change.
func DeriveOldDatabaseKey(username, password string) ([]byte, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	return deriveKey([]byte(password), derivationSalt(oldDatabaseKeyContext, username)), nil
}

// DeriveNodePrivateKey gives a v2 node private key from the store key. The
// recovery phrase is that store key, so the phrase and the login and password
// that derive it all bring the node back, and a new pair gives the node a new
// key and NodeId.
func DeriveNodePrivateKey(storeKey []byte, network string) (ed25519.PrivateKey, error) {
	if len(storeKey) == 0 {
		return nil, ErrEmptyPassword
	}
	seed, err := hkdf.Key(sha256.New, storeKey, nil, nodePrivateKeyContext+"\x00"+network, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	defer Wipe(seed)
	return GenerateKeyFromSeed(seed)
}

func DeriveWalletSeed(identityKey ed25519.PrivateKey, network, username string) []byte {
	return deriveKey(identityKey, derivationSalt(walletSeedContext, network, username))
}

func derivationSalt(parts ...string) []byte {
	return ConvertToSHA256([]byte(strings.Join(parts, "\x00")))
}
