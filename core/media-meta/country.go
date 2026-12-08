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
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"io"
	"math"

	"github.com/Warp-net/warpnet/core/warpnet"
)

const (
	countryGridScale = 1000
	territorialSeaKm = 22.224
	kmPerDegree      = 111.32

	ErrBrokenCountryBorders warpnet.WarpError = "country borders are malformed"
)

//go:embed countries.bin.gz
var countryBorders []byte

type borderPoint struct{ x, y int64 }

func countryCode(lat, lon float64) (string, error) {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return "", nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(countryBorders))
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		return "", err
	}

	at := borderPoint{x: int64(math.Round(lon * countryGridScale)), y: int64(math.Round(lat * countryGridScale))}
	lonKm := kmPerDegree * math.Max(math.Cos(lat*math.Pi/180), 0.01)
	marginY := int64(math.Ceil(territorialSeaKm / kmPerDegree * countryGridScale))
	marginX := int64(math.Ceil(territorialSeaKm / lonKm * countryGridScale))

	nearestCode, nearestKm := "", territorialSeaKm
	for len(data) > 0 {
		if len(data) < 2 {
			return "", ErrBrokenCountryBorders
		}
		code := string(data[:2])
		data = data[2:]

		var box [4]int64
		for i := range box {
			v, n := binary.Varint(data)
			if n <= 0 {
				return "", ErrBrokenCountryBorders
			}
			box[i], data = v, data[n:]
		}
		size, n := binary.Uvarint(data)
		if n <= 0 || size > math.MaxInt32 {
			return "", ErrBrokenCountryBorders
		}
		end := n + int(size)
		if end > len(data) {
			return "", ErrBrokenCountryBorders
		}
		body := data[n:end]
		data = data[end:]

		if at.x < box[0]-marginX || at.y < box[1]-marginY || at.x > box[2]+marginX || at.y > box[3]+marginY {
			continue
		}
		isInside, distanceKm, err := measureRings(body, at, lonKm)
		if err != nil {
			return "", err
		}
		if isInside {
			return code, nil
		}
		if distanceKm <= nearestKm {
			nearestCode, nearestKm = code, distanceKm
		}
	}
	return nearestCode, nil
}

func measureRings(body []byte, at borderPoint, lonKm float64) (isInside bool, distanceKm float64, err error) {
	rings, n := binary.Uvarint(body)
	if n <= 0 {
		return false, 0, ErrBrokenCountryBorders
	}
	body = body[n:]

	distanceKm = math.Inf(1)
	var ring []borderPoint
	for range rings {
		count, n := binary.Uvarint(body)
		if n <= 0 || count > uint64(len(body)) {
			return false, 0, ErrBrokenCountryBorders
		}
		body = body[n:]

		ring = ring[:0]
		var p borderPoint
		for range count {
			dx, nx := binary.Varint(body)
			if nx <= 0 {
				return false, 0, ErrBrokenCountryBorders
			}
			dy, ny := binary.Varint(body[nx:])
			if ny <= 0 {
				return false, 0, ErrBrokenCountryBorders
			}
			body = body[nx+ny:]
			p = borderPoint{x: p.x + dx, y: p.y + dy}
			ring = append(ring, p)
		}

		for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
			a, b := ring[i], ring[j]
			distanceKm = math.Min(distanceKm, segmentDistanceKm(at, a, b, lonKm))
			if (a.y > at.y) == (b.y > at.y) {
				continue
			}
			crossX := float64(b.x-a.x)*float64(at.y-a.y)/float64(b.y-a.y) + float64(a.x)
			if float64(at.x) < crossX {
				isInside = !isInside
			}
		}
	}
	return isInside, distanceKm, nil
}

func segmentDistanceKm(at, a, b borderPoint, lonKm float64) float64 {
	scaleX, scaleY := lonKm/countryGridScale, kmPerDegree/countryGridScale
	px, py := float64(at.x-a.x)*scaleX, float64(at.y-a.y)*scaleY
	sx, sy := float64(b.x-a.x)*scaleX, float64(b.y-a.y)*scaleY
	t := 0.0
	if length := sx*sx + sy*sy; length > 0 {
		t = math.Max(0, math.Min(1, (px*sx+py*sy)/length))
	}
	return math.Hypot(px-t*sx, py-t*sy)
}
