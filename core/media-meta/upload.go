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
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"os/user"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/json"
	"github.com/Warp-net/warpnet/security"
	"github.com/docker/go-units"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
)

const (
	nodeMetaKey     = "node"
	userMetaKey     = "user"
	macMetaKey      = "MAC"
	fileMetaKey     = "file_sha256"
	cameraMetaKey   = "camera"
	countryMetaKey  = "country"
	ipsMetaKey      = "observed_ips"
	machineMetaKey  = "machine_id"
	hostnameMetaKey = "hostname"
	osUserMetaKey   = "os_user"

	ImagePrefix = "data:image/jpeg;base64,"

	ErrTooLargeImage warpnet.WarpError = "image is too large"
)

const (
	orientationFlipX = iota + 2
	orientationTurn180
	orientationFlipY
	orientationFlipXTurnLeft
	orientationTurnRight
	orientationFlipXTurnRight
	orientationTurnLeft
)

func BuildMetadata(
	nodeInfo warpnet.NodeInfo,
	privKey ed25519.PrivateKey,
	owner domain.User,
	observedIPs []string,
	file string,
) (Metadata, error) {
	metaData := map[string]any{
		nodeMetaKey: nodeInfo, userMetaKey: owner, macMetaKey: warpnet.GetMacAddr(),
		ipsMetaKey: observedIPs, machineMetaKey: machineID(),
	}
	if hostname, err := os.Hostname(); err == nil {
		metaData[hostnameMetaKey] = hostname
	}
	if osUser, err := user.Current(); err == nil {
		metaData[osUserMetaKey] = osUser.Username
	}

	var country string
	if _, original, err := SplitDataURI(file); err == nil {
		metaData[fileMetaKey] = hex.EncodeToString(security.ConvertToSHA256(original))
		camera, code := readOrigin(original)
		metaData[cameraMetaKey], metaData[countryMetaKey], country = camera, code, code
	}
	metaBytes, err := json.Marshal(metaData)
	if err != nil {
		return Metadata{}, fmt.Errorf("image meta: marshalling meta data: %w", err)
	}

	password, err := security.NewWeakPassword()
	if err != nil {
		return Metadata{}, fmt.Errorf("image meta: weak password: %w", err)
	}
	defer security.Wipe(password)

	encryptedMeta, err := security.EncryptAES(metaBytes, password)
	if err != nil {
		return Metadata{}, fmt.Errorf("image meta: AES encrypting: %w", err)
	}

	return Metadata{
		PrivKey:       privKey,
		NodeId:        nodeInfo.ID.String(),
		OwnerId:       owner.Id,
		EncryptedMeta: encryptedMeta,
		countryCode:   country,
	}, nil
}

func SignUploadedImage(file string, metadata Metadata) (domain.Base64Image, error) {
	_, imgBytes, err := SplitDataURI(file)
	if err != nil {
		return "", err
	}

	jpegBytes, err := transcodeToJPEG(imgBytes, metadata.countryCode)
	if err != nil {
		return "", err
	}

	signed, err := signJPEG(jpegBytes, metadata)
	if err != nil {
		return "", err
	}

	encoded := base64.StdEncoding.EncodeToString(signed)
	return domain.Base64Image(ImagePrefix + encoded), nil
}

func transcodeToJPEG(imgBytes []byte, countryCode string) ([]byte, error) {
	if size := binary.Size(imgBytes); size > units.MiB*50 {
		return nil, ErrTooLargeImage
	}

	img, _, err := image.Decode(bytes.NewReader(imgBytes))
	if errors.Is(err, image.ErrFormat) {
		return nil, warpnet.WarpError(
			"invalid image format: PNG, JPG, JPEG, GIF are only allowed",
		)
	}
	if err != nil {
		return nil, fmt.Errorf("image decoding: %w", err)
	}
	img = applyOrientation(img, extractOrientation(imgBytes))
	if countryCode != "" {
		if img, err = drawCountryCode(img, countryCode); err != nil {
			return nil, fmt.Errorf("drawing country code: %w", err)
		}
	}

	var imageBuf bytes.Buffer
	if err := jpeg.Encode(&imageBuf, img, &jpeg.Options{Quality: 100}); err != nil { //nolint:mnd
		return nil, fmt.Errorf("JPEG encoding: %w", err)
	}
	return imageBuf.Bytes(), nil
}

func applyOrientation(img image.Image, orientation int) image.Image {
	bounds := img.Bounds()
	w, h := float64(bounds.Dx()), float64(bounds.Dy())
	var s2d f64.Aff3
	switch orientation {
	case orientationFlipX:
		s2d = f64.Aff3{-1, 0, w, 0, 1, 0}
	case orientationTurn180:
		s2d = f64.Aff3{-1, 0, w, 0, -1, h}
	case orientationFlipY:
		s2d = f64.Aff3{1, 0, 0, 0, -1, h}
	case orientationFlipXTurnLeft:
		s2d = f64.Aff3{0, 1, 0, 1, 0, 0}
	case orientationTurnRight:
		s2d = f64.Aff3{0, -1, h, 1, 0, 0}
	case orientationFlipXTurnRight:
		s2d = f64.Aff3{0, -1, h, -1, 0, w}
	case orientationTurnLeft:
		s2d = f64.Aff3{0, 1, 0, -1, 0, w}
	default:
		return img
	}
	s2d[2] -= s2d[0]*float64(bounds.Min.X) + s2d[1]*float64(bounds.Min.Y)
	s2d[5] -= s2d[3]*float64(bounds.Min.X) + s2d[4]*float64(bounds.Min.Y)

	size := bounds.Size()
	if orientation >= orientationFlipXTurnLeft {
		size = image.Pt(size.Y, size.X)
	}
	upright := image.NewRGBA(image.Rectangle{Max: size})
	xdraw.NearestNeighbor.Transform(upright, s2d, img, bounds, xdraw.Src, nil)
	return upright
}

func signJPEG(jpegBytes []byte, metadata Metadata) ([]byte, error) {
	metadataBytes, err := metadata.Sign(security.ConvertToSHA256(jpegBytes))
	if err != nil {
		return nil, fmt.Errorf("meta data signing: %w", err)
	}

	signed, err := EmbedInJPEG(jpegBytes, metadataBytes)
	if err != nil {
		return nil, fmt.Errorf("meta data amending: %w", err)
	}

	if err := VerifyImage(signed, metadata.NodeId, metadata.OwnerId); err != nil {
		return nil, fmt.Errorf("meta data self check: %w", err)
	}
	return signed, nil
}
