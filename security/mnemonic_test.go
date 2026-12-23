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

//nolint:all
package security

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var mnemonicVectors = map[string]string{
	strings.Repeat("00", 32): strings.Repeat("abandon ", 23) + "art",
	strings.Repeat("7f", 32): "legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth title",
	strings.Repeat("80", 32): "letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic bless",
	strings.Repeat("ff", 32): strings.Repeat("zoo ", 23) + "vote",
}

func TestMnemonicWordlist_IsOfficialBIP39English(t *testing.T) {
	require.Len(t, mnemonicWords, 2048)
	assert.Equal(t, "abandon", mnemonicWords[0])
	assert.Equal(t, "zoo", mnemonicWords[2047])
	assert.True(t, strings.Compare(mnemonicWords[0], mnemonicWords[1]) < 0)
}

func TestEncodeMnemonic_MatchesBIP39Vectors(t *testing.T) {
	for keyHex, phrase := range mnemonicVectors {
		key, err := hex.DecodeString(keyHex)
		require.NoError(t, err)

		got, err := EncodeMnemonic(key)
		require.NoError(t, err)
		assert.Equal(t, phrase, got)

		decoded, err := DecodeMnemonic(phrase)
		require.NoError(t, err)
		assert.Equal(t, key, decoded)
	}
}

func TestEncodeMnemonic_RoundTripsADatabaseKey(t *testing.T) {
	key, err := DeriveDatabaseKey("user", "Password1!")
	require.NoError(t, err)

	phrase, err := EncodeMnemonic(key)
	require.NoError(t, err)
	assert.Len(t, strings.Fields(phrase), 24)

	decoded, err := DecodeMnemonic(phrase)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(key, decoded))
}

func TestEncodeMnemonic_RejectsOtherKeySizes(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33} {
		_, err := EncodeMnemonic(make([]byte, size))
		assert.ErrorIs(t, err, ErrInvalidMnemonic, size)
	}
}

func TestDecodeMnemonic_NormalizesCaseAndSpacing(t *testing.T) {
	phrase := mnemonicVectors[strings.Repeat("7f", 32)]
	want, err := DecodeMnemonic(phrase)
	require.NoError(t, err)
	got, err := DecodeMnemonic("  " + strings.ToUpper(strings.ReplaceAll(phrase, " ", "\n  ")) + " ")
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestDecodeMnemonic_RejectsInvalidPhrases(t *testing.T) {
	zero := mnemonicVectors[strings.Repeat("00", 32)]
	invalid := []string{
		"",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
		strings.TrimSuffix(zero, " art"),
		strings.TrimSuffix(zero, " art") + " abandon",
		strings.TrimSuffix(zero, " art") + " arts",
		zero + " art",
	}
	for _, phrase := range invalid {
		_, err := DecodeMnemonic(phrase)
		assert.ErrorIs(t, err, ErrInvalidMnemonic, phrase)
	}
}
