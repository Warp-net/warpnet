// Copyright 2025 Vadim Filin
// SPDX-License-Identifier: AGPL-3.0-or-later

//nolint:all
package media_meta

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	exif "github.com/dsoprea/go-exif/v3"
	exifcommon "github.com/dsoprea/go-exif/v3/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func darkJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for x := 0; x < 400; x++ {
		for y := 0; y < 300; y++ {
			img.Set(x, y, color.RGBA{R: 20, G: 20, B: 20, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}))
	return buf.Bytes()
}

func cameraJPEG(t *testing.T, isGeotagged bool) []byte {
	t.Helper()

	segments, err := parseJPEGSegments(darkJPEG(t))
	require.NoError(t, err)

	ifdMapping, err := exifcommon.NewIfdMappingWithStandard()
	require.NoError(t, err)
	tagIndex := exif.NewTagIndex()
	require.NoError(t, exif.LoadStandardTags(tagIndex))

	rootIb := exif.NewIfdBuilder(ifdMapping, tagIndex, exifcommon.IfdStandardIfdIdentity, exifcommon.EncodeDefaultByteOrder)
	require.NoError(t, rootIb.SetStandardWithName("Make", "Fujifilm"))
	require.NoError(t, rootIb.SetStandardWithName("Model", "X-T5"))

	exifIb, err := exif.GetOrCreateIbFromRootIb(rootIb, "IFD/Exif")
	require.NoError(t, err)
	require.NoError(t, exifIb.SetStandardWithName("BodySerialNumber", "1234567"))

	if isGeotagged {
		gpsIb, err := exif.GetOrCreateIbFromRootIb(rootIb, "IFD/GPSInfo")
		require.NoError(t, err)
		require.NoError(t, gpsIb.SetStandardWithName("GPSLatitudeRef", "N"))
		require.NoError(t, gpsIb.SetStandardWithName("GPSLatitude", []exifcommon.Rational{{Numerator: 41, Denominator: 1}, {Numerator: 42, Denominator: 1}, {Numerator: 5432, Denominator: 100}}))
		require.NoError(t, gpsIb.SetStandardWithName("GPSLongitudeRef", "E"))
		require.NoError(t, gpsIb.SetStandardWithName("GPSLongitude", []exifcommon.Rational{{Numerator: 44, Denominator: 1}, {Numerator: 48, Denominator: 1}, {Numerator: 1560, Denominator: 100}}))
	}
	require.NoError(t, segments.SetExif(rootIb))

	var buf bytes.Buffer
	require.NoError(t, segments.Write(&buf))
	return buf.Bytes()
}

func mp4Box(boxType string, payloads ...[]byte) []byte {
	size := 8
	for _, p := range payloads {
		size += len(p)
	}
	out := binary.BigEndian.AppendUint32(nil, uint32(size))
	out = append(out, boxType...)
	for _, p := range payloads {
		out = append(out, p...)
	}
	return out
}

func geotaggedMP4(location string) []byte {
	xyz := mp4Box("\xa9xyz", []byte{0, byte(len(location)), 0x15, 0xc7}, []byte(location))
	return append(minimalMP4(), mp4Box("moov", mp4Box("udta", xyz))...)
}

func TestReadOrigin_Photo(t *testing.T) {
	camera, jurisdiction := readOrigin(cameraJPEG(t, true))
	assert.Equal(t, "GE", jurisdiction)
	assert.Equal(t, "Fujifilm", camera["Make"])
	assert.Equal(t, "X-T5", camera["Model"])
	assert.Equal(t, "1234567", camera["BodySerialNumber"])
}

func TestReadOrigin_PhotoWithoutGPS(t *testing.T) {
	camera, jurisdiction := readOrigin(cameraJPEG(t, false))
	assert.Empty(t, jurisdiction)
	assert.Equal(t, "Fujifilm", camera["Make"])
}

func TestReadOrigin_Video(t *testing.T) {
	_, jurisdiction := readOrigin(geotaggedMP4("-33.8688+151.2093+012.000/"))
	assert.Equal(t, "AU", jurisdiction)

	_, jurisdiction = readOrigin(minimalMP4())
	assert.Empty(t, jurisdiction)
}

func TestReadOrigin_NoExif(t *testing.T) {
	camera, jurisdiction := readOrigin(darkJPEG(t))
	assert.Empty(t, camera)
	assert.Empty(t, jurisdiction)
}

func brightPixels(img image.Image, area image.Rectangle) int {
	count := 0
	for x := area.Min.X; x < area.Max.X; x++ {
		for y := area.Min.Y; y < area.Max.Y; y++ {
			r, _, _, _ := img.At(x, y).RGBA()
			if r>>8 > 128 {
				count++
			}
		}
	}
	return count
}

func signedUpload(t *testing.T, file string) image.Image {
	t.Helper()
	meta, err := BuildMetadata(
		warpnet.NodeInfo{ID: signerID, OwnerId: "alice"},
		signerKey,
		domain.User{Id: "alice", NodeId: signerID.String()},
		file,
	)
	require.NoError(t, err)

	signed, err := SignUploadedImage(file, meta)
	require.NoError(t, err)
	_, raw, err := SplitDataURI(string(signed))
	require.NoError(t, err)
	require.NoError(t, VerifyImage(raw, signerID.String(), "alice"))
	img, err := jpeg.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	return img
}

func TestSignUploadedImage_StampsTheJurisdictionInTheCorner(t *testing.T) {
	img := signedUpload(t, ImagePrefix+base64.StdEncoding.EncodeToString(cameraJPEG(t, true)))
	b := img.Bounds()

	assert.Positive(t, brightPixels(img, image.Rect(b.Max.X*3/4, b.Max.Y*3/4, b.Max.X, b.Max.Y)))
	assert.Zero(t, brightPixels(img, image.Rect(0, 0, b.Max.X*3/4, b.Max.Y*3/4)))
}

func TestSignUploadedImage_NoGPSNoStamp(t *testing.T) {
	img := signedUpload(t, ImagePrefix+base64.StdEncoding.EncodeToString(cameraJPEG(t, false)))
	assert.Zero(t, brightPixels(img, img.Bounds()))
}

func TestSignUploadedImage_ThumbnailCarriesTheVideoJurisdiction(t *testing.T) {
	videoFile := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(geotaggedMP4("+41.7151+044.8271/"))
	meta, err := BuildMetadata(
		warpnet.NodeInfo{ID: signerID, OwnerId: "alice"},
		signerKey,
		domain.User{Id: "alice", NodeId: signerID.String()},
		videoFile,
	)
	require.NoError(t, err)

	thumbnail, err := SignUploadedImage(ImagePrefix+base64.StdEncoding.EncodeToString(darkJPEG(t)), meta)
	require.NoError(t, err)
	_, raw, err := SplitDataURI(string(thumbnail))
	require.NoError(t, err)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Positive(t, brightPixels(img, img.Bounds()))
}
