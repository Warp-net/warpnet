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

package video

import (
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"

	"github.com/Warp-net/warpnet/core/warpnet"
)

const (
	udtaType = "udta"
	xyzType  = "\xa9xyz"
	metaType = "meta"
	keysType = "keys"
	ilstType = "ilst"
	dataType = "data"
	hdlrType = "hdlr"
	lociType = "loci"
	freeType = "free"

	appleLocationKey = "com.apple.quicktime.location.ISO6709"

	ErrNoLocation warpnet.WarpError = "video carries no location"
)

var iso6709Degrees = regexp.MustCompile(`^([+-]\d{2}(?:\.\d+)?)([+-]\d{3}(?:\.\d+)?)`)

func Location(b []byte) (lat, lon float64, err error) {
	moov := childPayload(b, moovType)
	if moov == nil {
		return 0, 0, ErrNoLocation
	}
	if xyz := childPayload(childPayload(moov, udtaType), xyzType); len(xyz) > 4 { //nolint:mnd
		return parseISO6709(string(xyz[4:]))
	}
	if value := appleLocation(childPayload(moov, metaType)); value != "" {
		return parseISO6709(value)
	}
	return 0, 0, ErrNoLocation
}

func HideLocation(b []byte) error {
	boxes, err := walkBoxes(b)
	if err != nil {
		return err
	}
	for _, moov := range boxes {
		if moov.boxType != moovType {
			continue
		}
		children, err := walkBoxes(moov.payload)
		if err != nil {
			return err
		}
		for _, child := range children {
			switch child.boxType {
			case metaType:
				blankBox(moov.payload, child)
			case udtaType:
				items, err := walkBoxes(child.payload)
				if err != nil {
					return err
				}
				for _, item := range items {
					if item.boxType == xyzType || item.boxType == lociType {
						blankBox(child.payload, item)
					}
				}
			}
		}
	}
	return nil
}

func blankBox(within []byte, box isoBox) {
	copy(within[box.offset+4:], freeType)
	clear(box.payload)
}

func childPayload(b []byte, boxType string) []byte {
	if b == nil {
		return nil
	}
	boxes, err := walkBoxes(b)
	if err != nil {
		return nil
	}
	for _, box := range boxes {
		if box.boxType == boxType {
			return box.payload
		}
	}
	return nil
}

func appleLocation(meta []byte) string {
	if len(meta) < 8 { //nolint:mnd
		return ""
	}
	if string(meta[4:8]) != hdlrType {
		meta = meta[4:]
	}
	keys := childPayload(meta, keysType)
	if len(keys) < 8 { //nolint:mnd
		return ""
	}
	count := binary.BigEndian.Uint32(keys[4:8])
	entries := keys[8:]
	index := uint32(0)
	for i := uint32(1); i <= count && len(entries) >= 8; i++ {
		size := binary.BigEndian.Uint32(entries[:4])
		if size < 8 || uint64(size) > uint64(len(entries)) {
			return ""
		}
		if string(entries[8:size]) == appleLocationKey {
			index = i
			break
		}
		entries = entries[size:]
	}
	if index == 0 {
		return ""
	}

	items, err := walkBoxes(childPayload(meta, ilstType))
	if err != nil {
		return ""
	}
	var want [4]byte
	binary.BigEndian.PutUint32(want[:], index)
	for _, item := range items {
		if item.boxType != string(want[:]) {
			continue
		}
		if data := childPayload(item.payload, dataType); len(data) > 8 { //nolint:mnd
			return string(data[8:])
		}
	}
	return ""
}

func parseISO6709(value string) (lat, lon float64, err error) {
	parts := iso6709Degrees.FindStringSubmatch(strings.TrimSpace(value))
	if parts == nil {
		return 0, 0, ErrNoLocation
	}
	if lat, err = strconv.ParseFloat(parts[1], 64); err != nil || lat < -90 || lat > 90 {
		return 0, 0, ErrNoLocation
	}
	if lon, err = strconv.ParseFloat(parts[2], 64); err != nil || lon < -180 || lon > 180 {
		return 0, 0, ErrNoLocation
	}
	return lat, lon, nil
}
