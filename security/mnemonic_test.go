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
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const zeroEntropyPhrase = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

func TestMnemonicWordlist_IsOfficialBIP39English(t *testing.T) {
	require.Len(t, mnemonicWords, 2048)
	assert.Equal(t, "abandon", mnemonicWords[0])
	assert.Equal(t, "zoo", mnemonicWords[2047])
	assert.True(t, strings.Compare(mnemonicWords[0], mnemonicWords[1]) < 0)
}

func TestDeriveMnemonicSeed_MatchesBIP39Vector(t *testing.T) {
	seed, err := DeriveMnemonicSeed(zeroEntropyPhrase)
	require.NoError(t, err)
	assert.Equal(t,
		"5eb00bbddcf069084889a8ab9155568165f5c453ccb85e70811aaed6f6da5fc19a5ac40b389cd370d086206dec8aa6c43daea6690f20ad3d8d48b2d2ce9e38e4",
		hex.EncodeToString(seed),
	)
}

func TestDeriveMnemonicSeed_AcceptsOfficialVectors(t *testing.T) {
	vectors := []string{
		"legal winner thank year wave sausage worth useful legal winner thank yellow",
		"letter advice cage absurd amount doctor acoustic avoid letter advice cage above",
		"zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo wrong",
		"legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth useful legal will",
		"zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo vote",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon art",
	}
	for _, phrase := range vectors {
		_, err := DeriveMnemonicSeed(phrase)
		assert.NoError(t, err, phrase)
	}
}

func TestDeriveMnemonicSeed_NormalizesCaseAndSpacing(t *testing.T) {
	want, err := DeriveMnemonicSeed(zeroEntropyPhrase)
	require.NoError(t, err)
	got, err := DeriveMnemonicSeed("  " + strings.ToUpper(strings.ReplaceAll(zeroEntropyPhrase, " ", "\n  ")) + " ")
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestDeriveMnemonicSeed_RejectsInvalidPhrases(t *testing.T) {
	invalid := []string{
		"",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abouts",
		strings.TrimSuffix(zeroEntropyPhrase, " about") + " about about",
	}
	for _, phrase := range invalid {
		_, err := DeriveMnemonicSeed(phrase)
		assert.ErrorIs(t, err, ErrInvalidMnemonic, phrase)
	}
}

func TestNewMnemonic_ProducesValidDistinctPhrases(t *testing.T) {
	first, err := NewMnemonic()
	require.NoError(t, err)
	second, err := NewMnemonic()
	require.NoError(t, err)

	assert.Len(t, strings.Fields(first), 12)
	assert.NotEqual(t, first, second)
	for _, phrase := range []string{first, second} {
		_, err := DeriveMnemonicSeed(phrase)
		assert.NoError(t, err, phrase)
	}
}
