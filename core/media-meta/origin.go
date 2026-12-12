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
	"slices"

	"github.com/Warp-net/warpnet/core/video"
	exif "github.com/dsoprea/go-exif/v3"
	exifcommon "github.com/dsoprea/go-exif/v3/common"
)

const (
	gpsLatitudeTag     = "GPSLatitude"
	gpsLatitudeRefTag  = "GPSLatitudeRef"
	gpsLongitudeTag    = "GPSLongitude"
	gpsLongitudeRefTag = "GPSLongitudeRef"
)

var degreeParts = [3]float64{1, 60, 3600}

var cameraTagNames = []string{
	"Make", "Model", "Software", "BodySerialNumber",
	"LensMake", "LensModel", "LensSerialNumber",
	"DateTimeOriginal", "OffsetTimeOriginal",
}

func readOrigin(original []byte) (camera map[string]string, jurisdiction string) {
	if video.IsISOBaseMediaFile(original) {
		lat, lon, err := video.Location(original)
		if err != nil {
			return nil, ""
		}
		jurisdiction, _ = findJurisdiction(lat, lon)
		return nil, jurisdiction
	}

	rawExif, err := exif.SearchAndExtractExif(original)
	if err != nil {
		return nil, ""
	}
	tags, _, err := exif.GetFlatExifData(rawExif, nil)
	if err != nil {
		return nil, ""
	}

	camera = map[string]string{}
	values := map[string]any{}
	refs := map[string]string{}
	for _, tag := range tags {
		if _, isSeen := values[tag.TagName]; isSeen {
			continue
		}
		values[tag.TagName] = tag.Value
		refs[tag.TagName] = tag.FormattedFirst
		if slices.Contains(cameraTagNames, tag.TagName) && tag.FormattedFirst != "" {
			camera[tag.TagName] = tag.FormattedFirst
		}
	}

	lat, isLatitude := degrees(values[gpsLatitudeTag], refs[gpsLatitudeRefTag], "S")
	lon, isLongitude := degrees(values[gpsLongitudeTag], refs[gpsLongitudeRefTag], "W")
	if !isLatitude || !isLongitude {
		return camera, ""
	}
	jurisdiction, _ = findJurisdiction(lat, lon)
	return camera, jurisdiction
}

func degrees(value any, ref, negativeRef string) (float64, bool) {
	parts, ok := value.([]exifcommon.Rational)
	if !ok || len(parts) != 3 { //nolint:mnd
		return 0, false
	}
	total := 0.0
	for i, part := range parts {
		if part.Denominator == 0 {
			return 0, false
		}
		total += float64(part.Numerator) / float64(part.Denominator) / degreeParts[i]
	}
	if ref == negativeRef {
		total = -total
	}
	return total, true
}
