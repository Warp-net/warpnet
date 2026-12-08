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

package media_meta

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFindJurisdiction(t *testing.T) {
	for name, tc := range map[string]struct {
		lat, lon float64
		code     string
	}{
		"Tbilisi":              {41.7151, 44.8271, "GE"},
		"Berlin":               {52.52, 13.405, "DE"},
		"Paris":                {48.8566, 2.3522, "FR"},
		"New York":             {40.7128, -74.006, "US"},
		"Sydney":               {-33.8688, 151.2093, "AU"},
		"Buenos Aires":         {-34.6037, -58.3816, "AR"},
		"Lesotho inside SA":    {-29.31, 27.48, "LS"},
		"Johannesburg":         {-26.2041, 28.0473, "ZA"},
		"Vatican is too small": {41.9029, 12.4534, "IT"},
		"Fiji across 180":      {-16.6, 179.4, "FJ"},
		"Chukotka across 180":  {65.5, -175.0, "RU"},
		"Kaliningrad":          {54.71, 20.51, "RU"},
		"Atlantic":             {30.0, -40.0, ""},
		"Batumi seafront":      {41.6505, 41.6300, "GE"},
		"Black Sea, 60 km out": {42.0, 41.0, ""},
		"North Pole":           {90, 0, ""},
		"out of range":         {91, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			code, err := findJurisdiction(tc.lat, tc.lon)
			require.NoError(t, err)
			require.Equal(t, tc.code, code)
		})
	}
}
