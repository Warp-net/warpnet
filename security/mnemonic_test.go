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
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	root "github.com/Warp-net/warpnet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var mnemonicVectors = map[string]string{
	strings.Repeat("00", 32): strings.Repeat("abandon ", 23) + "art",
	strings.Repeat("7f", 32): "legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth useful legal winner thank year wave sausage worth title",
	strings.Repeat("80", 32): "letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic avoid letter advice cage absurd amount doctor acoustic bless",
	strings.Repeat("ff", 32): strings.Repeat("zoo ", 23) + "vote",
	// Trezor's python-mnemonic vectors for 256-bit entropy.
	"68a79eaca2324873eacc50cb9c6eca8cc68ea5d936f98787c60c7ebc74e6ce7c": "hamster diagram private dutch cause delay private meat slide toddler razor book happy fancy gospel tennis maple dilemma loan word shrug inflict delay length",
	"9f6a2878b2520799a44ef18bc7df394e7061a224d2c33cd015b157d746869863": "panda eyebrow bullet gorilla call smoke muffin taste mesh discover soft ostrich alcohol speed nation flash devote level hobby quick inner drive ghost inside",
	"066dca1a2bb7e8a1db2832148ce9933eea0f3ac9548d793112d9a95c9407efad": "all hour make first leader extend hole alien behind guard gospel lava path output census museum junior mass reopen famous sing advance salt reform",
	"f585c11aec520db57dd353c69554b21a89b20fb0650966fa0a9d6f74fd989d8f": "void come effort suffer camp survey warrior heavy shoot primary clutch crush open amazing screen patrol group space point ten exist slush involve unfold",
}

func TestMnemonicWordlist_IsOfficialBIP39English(t *testing.T) {
	require.Len(t, mnemonicWords, 2048)
	assert.Equal(t, "abandon", mnemonicWords[0])
	assert.Equal(t, "zoo", mnemonicWords[2047])
	// Hash the words, not the file: a Windows checkout turns its LF into CRLF.
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(root.GetMnemonicWordlist()), "\n") + "\n"))
	assert.Equal(t, "2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda", hex.EncodeToString(sum[:]),
		"the word list must be the official english.txt")
}

func TestMnemonicWordlist_KeepsTheBIP39Properties(t *testing.T) {
	prefixes := map[string]string{}
	for i, word := range mnemonicWords {
		if i > 0 {
			require.Less(t, mnemonicWords[i-1], word, "binary search needs a strictly sorted list")
		}
		for _, r := range word {
			require.True(t, r >= 'a' && r <= 'z', "%q is not plain lowercase ASCII", word)
		}
		require.GreaterOrEqual(t, len(word), 3)
		prefix := word[:min(4, len(word))]
		require.NotContains(t, prefixes, prefix, "%q and %q share the first four letters", prefixes[prefix], word)
		prefixes[prefix] = word
	}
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

func TestEncodeMnemonic_RoundTripsRandomKeys(t *testing.T) {
	seen := map[string]bool{}
	for range 5000 {
		key := make([]byte, 32)
		_, err := rand.Read(key)
		require.NoError(t, err)

		phrase, err := EncodeMnemonic(key)
		require.NoError(t, err)
		require.False(t, seen[phrase], "two keys gave one phrase")
		seen[phrase] = true
		again, err := EncodeMnemonic(key)
		require.NoError(t, err)
		require.Equal(t, phrase, again, "encoding must be deterministic")

		decoded, err := DecodeMnemonic(phrase)
		require.NoError(t, err)
		require.Equal(t, key, decoded)
	}
}

func TestEncodeMnemonic_ReachesEveryWordInEveryPosition(t *testing.T) {
	for position := range mnemonicWordCount - 1 {
		for index := range len(mnemonicWords) {
			key := make([]byte, 32)
			for bit := range mnemonicWordBits {
				if index>>(mnemonicWordBits-1-bit)&1 == 1 {
					pos := position*mnemonicWordBits + bit
					key[pos/8] |= 1 << (7 - pos%8)
				}
			}
			phrase, err := EncodeMnemonic(key)
			require.NoError(t, err)
			require.Equal(t, mnemonicWords[index], strings.Fields(phrase)[position])
			decoded, err := DecodeMnemonic(phrase)
			require.NoError(t, err)
			require.Equal(t, key, decoded)
		}
	}
}

func TestDecodeMnemonic_AcceptsExactlyEightLastWords(t *testing.T) {
	// The last word carries 3 key bits and the 8-bit checksum, so any 23 words
	// have exactly 2^3 valid endings, one per value of those bits.
	for _, keyHex := range []string{strings.Repeat("00", 32), strings.Repeat("ff", 32), "68a79eaca2324873eacc50cb9c6eca8cc68ea5d936f98787c60c7ebc74e6ce7c"} {
		key, err := hex.DecodeString(keyHex)
		require.NoError(t, err)
		phrase, err := EncodeMnemonic(key)
		require.NoError(t, err)
		words := strings.Fields(phrase)
		prefix := strings.Join(words[:23], " ")

		keys := map[string]bool{}
		for _, last := range mnemonicWords {
			if decoded, err := DecodeMnemonic(prefix + " " + last); err == nil {
				keys[hex.EncodeToString(decoded)] = true
			}
		}
		assert.Len(t, keys, 8, keyHex)
		assert.True(t, keys[keyHex])
	}
}

func TestDecodeMnemonic_CatchesMostWrongWords(t *testing.T) {
	key, err := hex.DecodeString("9f6a2878b2520799a44ef18bc7df394e7061a224d2c33cd015b157d746869863")
	require.NoError(t, err)
	phrase, err := EncodeMnemonic(key)
	require.NoError(t, err)
	words := strings.Fields(phrase)

	var tried, accepted int
	for position := range 23 {
		for _, word := range mnemonicWords {
			if word == words[position] {
				continue
			}
			typo := slicesWith(words, position, word)
			tried++
			decoded, err := DecodeMnemonic(strings.Join(typo, " "))
			if err != nil {
				continue
			}
			accepted++
			require.NotEqual(t, key, decoded, "a different phrase must never open the same key")
		}
	}
	// An 8-bit checksum lets about 1 in 256 wrong words through.
	assert.Less(t, float64(accepted)/float64(tried), 1.0/128, "accepted %d of %d", accepted, tried)
}

func TestDecodeMnemonic_SwappedWordsNeverGiveTheSameKey(t *testing.T) {
	key, err := hex.DecodeString("066dca1a2bb7e8a1db2832148ce9933eea0f3ac9548d793112d9a95c9407efad")
	require.NoError(t, err)
	phrase, err := EncodeMnemonic(key)
	require.NoError(t, err)
	words := strings.Fields(phrase)
	for i := range words {
		for j := i + 1; j < len(words); j++ {
			if words[i] == words[j] {
				continue
			}
			swapped := slicesWith(slicesWith(words, i, words[j]), j, words[i])
			decoded, err := DecodeMnemonic(strings.Join(swapped, " "))
			if err == nil {
				require.NotEqual(t, key, decoded, "swap %d<->%d", i, j)
			}
		}
	}
}

func TestDecodeMnemonic_SurvivesWhatPeopleCopyAndPaste(t *testing.T) {
	phrase := mnemonicVectors["f585c11aec520db57dd353c69554b21a89b20fb0650966fa0a9d6f74fd989d8f"]
	want, err := hex.DecodeString("f585c11aec520db57dd353c69554b21a89b20fb0650966fa0a9d6f74fd989d8f")
	require.NoError(t, err)

	accepted := map[string]string{
		"tabs":                 strings.ReplaceAll(phrase, " ", "\t"),
		"windows line endings": strings.ReplaceAll(phrase, " ", "\r\n"),
		"no-break spaces":      strings.ReplaceAll(phrase, " ", "\u00a0"),
		"one word per line":    "\n" + strings.ReplaceAll(phrase, " ", "\n") + "\n",
		"title case":           strings.Title(phrase), //nolint:staticcheck
		"shouting":             strings.ToUpper(phrase),
		"many spaces":          strings.ReplaceAll(phrase, " ", "     "),
	}
	for name, input := range accepted {
		got, err := DecodeMnemonic(input)
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}

	rejected := map[string]string{
		"numbered list":       numbered(phrase),
		"commas":              strings.ReplaceAll(phrase, " ", ", "),
		"quoted":              `"` + phrase + `"`,
		"trailing dot":        phrase + ".",
		"zero-width space":    strings.Replace(phrase, " ", " \u200b", 1),
		"cyrillic a":          strings.Replace(phrase, "camp", "cаmp", 1),
		"null byte":           strings.Replace(phrase, " ", "\x00", 1),
		"first letters only":  firstLetters(phrase, 4),
		"twice":               phrase + " " + phrase,
		"only spaces":         "   \n\t ",
		"a megabyte of words": strings.Repeat("abandon ", 1<<17),
	}
	for name, input := range rejected {
		_, err := DecodeMnemonic(input)
		assert.ErrorIs(t, err, ErrInvalidMnemonic, name)
	}
}

func TestDecodeMnemonic_HandsOutAFreshKeyEveryTime(t *testing.T) {
	phrase := mnemonicVectors[strings.Repeat("7f", 32)]
	first, err := DecodeMnemonic(phrase)
	require.NoError(t, err)
	Wipe(first)
	second, err := DecodeMnemonic(phrase)
	require.NoError(t, err)
	assert.Equal(t, bytes.Repeat([]byte{0x7f}, 32), second, "wiping one result must not touch the next")
}

func TestEncodeMnemonic_LeavesTheKeyAlone(t *testing.T) {
	key := bytes.Repeat([]byte{0xa5}, 32)
	_, err := EncodeMnemonic(key)
	require.NoError(t, err)
	assert.Equal(t, bytes.Repeat([]byte{0xa5}, 32), key)
}

func FuzzDecodeMnemonic(f *testing.F) {
	for _, phrase := range mnemonicVectors {
		f.Add(phrase)
	}
	f.Add("")
	f.Add("abandon")
	f.Add(strings.Repeat("zoo ", 24))
	f.Fuzz(func(t *testing.T, phrase string) {
		key, err := DecodeMnemonic(phrase)
		if err != nil {
			return
		}
		again, err := EncodeMnemonic(key)
		if err != nil {
			t.Fatalf("a decoded key must encode: %v", err)
		}
		if again != strings.Join(strings.Fields(strings.ToLower(phrase)), " ") {
			t.Fatalf("%q decoded to a key that encodes as %q", phrase, again)
		}
	})
}

func FuzzEncodeMnemonic(f *testing.F) {
	f.Add(bytes.Repeat([]byte{0}, 32))
	f.Add(bytes.Repeat([]byte{0xff}, 32))
	f.Add([]byte("short"))
	f.Fuzz(func(t *testing.T, key []byte) {
		phrase, err := EncodeMnemonic(key)
		if len(key) != 32 {
			if err == nil {
				t.Fatalf("a %d-byte key must be refused", len(key))
			}
			return
		}
		decoded, err := DecodeMnemonic(phrase)
		if err != nil || !bytes.Equal(decoded, key) {
			t.Fatalf("round trip failed for %x: %v", key, err)
		}
	})
}

func slicesWith(words []string, i int, word string) []string {
	out := append([]string(nil), words...)
	out[i] = word
	return out
}

func numbered(phrase string) string {
	var b strings.Builder
	for i, word := range strings.Fields(phrase) {
		b.WriteString(strings.Repeat(" ", min(i, 1)))
		b.WriteString(string(rune('1'+i%9)) + ". " + word)
	}
	return b.String()
}

func firstLetters(phrase string, n int) string {
	words := strings.Fields(phrase)
	for i, word := range words {
		words[i] = word[:min(n, len(word))]
	}
	return strings.Join(words, " ")
}
