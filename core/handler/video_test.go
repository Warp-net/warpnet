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
package handler

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/Warp-net/warpnet/core/media-meta"
	"github.com/Warp-net/warpnet/core/stream"
	"github.com/Warp-net/warpnet/core/video"
	"github.com/Warp-net/warpnet/core/warpnet"
	"github.com/Warp-net/warpnet/domain"
	"github.com/Warp-net/warpnet/event"
	"github.com/Warp-net/warpnet/json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func minimalMP4() []byte {
	return []byte{
		0x00, 0x00, 0x00, 0x18, // box size = 24
		'f', 't', 'y', 'p',
		'i', 's', 'o', 'm', // major brand
		0x00, 0x00, 0x02, 0x00, // minor version
		'i', 's', 'o', 'm',
		'm', 'p', '4', '1',
	}
}

func mp4DataURL(raw []byte) string {
	return "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(raw)
}

type videoRepoStub struct {
	stored domain.Base64Video
	thumbnail domain.Base64Image
	getErr error
}

func (v *videoRepoStub) SetImage(userId string, img domain.Base64Image) (domain.ImageKey, error) {
	v.thumbnail = img
	return "thumbnail-key", nil
}

func (v *videoRepoStub) GetVideo(userId, key string) (domain.Base64Video, error) {
	return v.stored, v.getErr
}

func (v *videoRepoStub) SetVideo(userId string, video domain.Base64Video) (domain.VideoKey, error) {
	v.stored = video
	return "video-key", nil
}

func (v *videoRepoStub) SetForeignVideoWithTTL(userId, key string, video domain.Base64Video) error {
	v.stored = video
	return nil
}

func TestUploadVideo_Success(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(minimalMP4())})
	assert.NoError(t, err)

	out, err := h(bt, s{})
	assert.NoError(t, err)

	resp, ok := out.(event.UploadVideoResponse)
	assert.True(t, ok)
	assert.Equal(t, "video-key", resp.Key)
	assert.True(t, strings.HasPrefix(string(repo.stored), "data:video/mp4;base64,"))
}

func TestUploadVideo_StoresTheThumbnailSentAlong(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(minimalMP4()), Thumbnail: testImagePNG})
	require.NoError(t, err)

	out, err := h(bt, s{})
	require.NoError(t, err)

	resp := out.(event.UploadVideoResponse)
	assert.Equal(t, "video-key", resp.Key)
	assert.Equal(t, "thumbnail-key", resp.ThumbnailKey)
	assert.True(t, strings.HasPrefix(string(repo.thumbnail), media_meta.ImagePrefix))
}

func TestUploadVideo_HidesTheLocation(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	location := "+41.7151+044.8271/"
	xyz := videoBox("\xa9xyz", []byte{0, byte(len(location)), 0x15, 0xc7}, []byte(location))
	file := bytes.Join([][]byte{minimalMP4(), videoBox("moov", videoBox("udta", xyz))}, nil)
	_, _, err := video.Location(file)
	require.NoError(t, err)

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(file)})
	require.NoError(t, err)
	_, err = h(bt, s{})
	require.NoError(t, err)

	stored := rawOf(t, string(repo.stored))
	_, _, err = video.Location(stored)
	require.ErrorIs(t, err, video.ErrNoLocation)
	assert.NotContains(t, string(stored), location)
	require.NoError(t, media_meta.VerifyVideo(stored, n{}.NodeInfo().ID.String(), n{}.NodeInfo().OwnerId))
}

func TestUploadVideo_BrokenThumbnailKeepsTheVideo(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(minimalMP4()), Thumbnail: "data:image/jpeg;base64,AAAA"})
	require.NoError(t, err)

	out, err := h(bt, s{})
	require.NoError(t, err)

	resp := out.(event.UploadVideoResponse)
	assert.Equal(t, "video-key", resp.Key)
	assert.Empty(t, resp.ThumbnailKey)
	assert.Empty(t, repo.thumbnail)
}

func videoBox(boxType string, payloads ...[]byte) []byte {
	box := binary.BigEndian.AppendUint32(nil, uint32(8+len(bytes.Join(payloads, nil))))
	return append(append(box, boxType...), bytes.Join(payloads, nil)...)
}

func TestUploadVideo_MovesMoovToFront(t *testing.T) {
	chunkOffsets := []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 32}
	moov := videoBox("moov", videoBox("trak", videoBox("mdia", videoBox("minf", videoBox("stbl", videoBox("stco", chunkOffsets))))))
	file := bytes.Join([][]byte{minimalMP4(), videoBox("mdat", []byte("CHNK")), moov}, nil)

	metadata, err := media_meta.BuildMetadata(signingInformer{"alice"}.NodeInfo(), testSignerKey, ownerOf("alice"), "")
	require.NoError(t, err)

	video, err := signUploadedVideo(mp4DataURL(file), metadata)
	require.NoError(t, err)

	stored := rawOf(t, string(video))
	assert.Less(t, bytes.Index(stored, []byte("moov")), bytes.Index(stored, []byte("mdat")))
	offset := binary.BigEndian.Uint32(stored[bytes.Index(stored, []byte("stco"))+12:])
	assert.Equal(t, "CHNK", string(stored[offset:offset+4]))
	assert.NoError(t, media_meta.VerifyVideo(stored, testSignerID.String(), "alice"))
}

func extractVideoMetaBox(t *testing.T, stored domain.Base64Video) []byte {
	t.Helper()

	_, encoded, ok := strings.Cut(string(stored), ",")
	assert.True(t, ok, "stored video must be a data URL")

	raw, err := base64.StdEncoding.DecodeString(encoded)
	assert.NoError(t, err)

	_, meta, err := media_meta.SplitVideo(raw)
	require.NoError(t, err)
	require.NotNil(t, meta, "stored video must carry a signed meta block")

	var block struct {
		EncryptedMeta []byte `json:"encrypted_meta"`
	}
	require.NoError(t, json.Unmarshal(meta, &block))

	return block.EncryptedMeta
}

// Video carries the same sealed metadata as images, but through a uuid box
// rather than EXIF. Without this the video path could regress unnoticed.
func TestUploadVideo_EmbedsSealedMetaBox(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(minimalMP4())})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.NoError(t, err)
	first := extractVideoMetaBox(t, repo.stored)
	assertSealedMediaMeta(t, first)

	_, err = h(bt, s{})
	assert.NoError(t, err)
	second := extractVideoMetaBox(t, repo.stored)
	assertSealedMediaMeta(t, second)

	assert.NotEqual(t, first, second, "each upload must seal under a fresh salt and nonce")
}

func TestUploadVideo_NoVideo(t *testing.T) {
	h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: ""})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.ErrorIs(t, err, ErrNoVideoProvided)
}

func TestUploadVideo_InvalidPayload(t *testing.T) {
	h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

	_, err := h([]byte("not json"), s{})
	assert.Error(t, err)
}

func TestUploadVideo_MissingBase64Signature(t *testing.T) {
	h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: "no-comma-here"})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.ErrorIs(t, err, media_meta.ErrInvalidBase64Signature)
}

func TestUploadVideo_UnsupportedFormatRejected(t *testing.T) {
	cases := map[string][]byte{
		"webm/matroska": {0x1A, 0x45, 0xDF, 0xA3, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		"png":           {0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D},
		"avi/riff":      {'R', 'I', 'F', 'F', 0x00, 0x00, 0x00, 0x00, 'A', 'V', 'I', ' '},
		"empty":         {},
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

			bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(raw)})
			assert.NoError(t, err)

			_, err = h(bt, s{})
			assert.ErrorIs(t, err, ErrUnsupportedVideo)
			assert.Contains(t, err.Error(), "MP4")
		})
	}
}

func movieLasting(milliseconds uint32) []byte {
	mvhd := binary.BigEndian.AppendUint32(make([]byte, 12), 1000)
	mvhd = binary.BigEndian.AppendUint32(mvhd, milliseconds)
	return bytes.Join([][]byte{minimalMP4(), videoBox("moov", videoBox("mvhd", mvhd))}, nil)
}

func TestUploadVideo_OneMinuteIsTheMaximum(t *testing.T) {
	metadata, err := media_meta.BuildMetadata(signingInformer{"alice"}.NodeInfo(), testSignerKey, ownerOf("alice"), "")
	require.NoError(t, err)

	for _, ms := range []uint32{59900, 60400} {
		_, err := signUploadedVideo(mp4DataURL(movieLasting(ms)), metadata)
		assert.NoError(t, err, ms)
	}
	_, err = signUploadedVideo(mp4DataURL(movieLasting(61000)), metadata)
	assert.ErrorIs(t, err, ErrTooLongVideo)
}

func TestUploadVideo_TooLarge(t *testing.T) {
	if testing.Short() {
		t.Skip("allocates >50 MiB")
	}
	oversized := make([]byte, maxVideoSize+1)
	copy(oversized, minimalMP4())

	h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

	bt, err := json.Marshal(event.UploadVideoEvent{Video: mp4DataURL(oversized)})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.ErrorIs(t, err, ErrTooLargeVideo)
}

func TestGetVideo_EmptyKey(t *testing.T) {
	h := StreamGetVideoHandler(videoStreamerStub{}, &videoRepoStub{}, u{})

	bt, err := json.Marshal(event.GetVideoEvent{UserId: "owner-id", Key: ""})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.ErrorIs(t, err, ErrEmptyVideoKey)
}

type videoStreamerStub struct {
	streamed *bool
}

func (v videoStreamerStub) GenericStream(nodeId string, path stream.WarpRoute, data any) ([]byte, error) {
	if v.streamed != nil {
	}
	return json.Marshal(event.GetVideoResponse{File: "from-peer"})
}

func (v videoStreamerStub) NodeInfo() warpnet.NodeInfo {
	return warpnet.NodeInfo{OwnerId: "owner-id"}
}

func TestGetVideo_ServesOwnVideo(t *testing.T) {
	stored := domain.Base64Video("data:video/mp4;base64,STORED")
	h := StreamGetVideoHandler(videoStreamerStub{}, &videoRepoStub{stored: stored}, u{})

	bt, err := json.Marshal(event.GetVideoEvent{UserId: "owner-id", Key: "abc"})
	assert.NoError(t, err)

	out, err := h(bt, s{})
	assert.NoError(t, err)

	resp, ok := out.(event.GetVideoResponse)
	assert.True(t, ok)
	assert.Equal(t, string(stored), resp.File)
	assert.Equal(t, int64(len(stored)), resp.Size)
	assert.False(t, resp.Deferred)
}

func TestGetVideo_DeferredWithholdsBytes(t *testing.T) {
	stored := domain.Base64Video("data:video/mp4;base64,STORED")
	h := StreamGetVideoHandler(videoStreamerStub{}, &videoRepoStub{stored: stored}, u{})

	bt, err := json.Marshal(event.GetVideoEvent{UserId: "owner-id", Key: "abc", Deferred: true})
	assert.NoError(t, err)

	out, err := h(bt, s{})
	assert.NoError(t, err)

	resp, ok := out.(event.GetVideoResponse)
	assert.True(t, ok)
	assert.Empty(t, resp.File, "deferred response must not carry the payload")
	assert.True(t, resp.Deferred)
	assert.Equal(t, int64(len(stored)), resp.Size, "size must still be reported")
}

func TestGetVideo_DeferredSkipsRemoteFetch(t *testing.T) {
	var streamed bool
	h := StreamGetVideoHandler(
		videoStreamerStub{streamed: &streamed},
		&videoRepoStub{},
		foreignUserRepo{},
	)

	bt, err := json.Marshal(event.GetVideoEvent{UserId: "someone-else", Key: "abc", Deferred: true})
	assert.NoError(t, err)

	out, err := h(bt, s{})
	assert.NoError(t, err)

	resp, ok := out.(event.GetVideoResponse)
	assert.True(t, ok)
	assert.True(t, resp.Deferred)
	assert.False(t, streamed, "deferred request must not hit the peer")
}

func TestVideoDataPrefix(t *testing.T) {
	mp4, ok := videoDataPrefix("data:video/mp4;base64")
	assert.True(t, ok)
	assert.Equal(t, "data:video/mp4;base64,", mp4)

	mov, ok := videoDataPrefix("data:video/quicktime;base64")
	assert.True(t, ok)
	assert.Equal(t, "data:video/quicktime;base64,", mov)

	_, ok = videoDataPrefix("data:text/html;base64")
	assert.False(t, ok, "a non-video MIME must never round-trip into a player")

	_, ok = videoDataPrefix("data:video/webm;base64")
	assert.False(t, ok)

	_, ok = videoDataPrefix("data:video/mp4")
	assert.False(t, ok, "non-base64 data URLs are not accepted")
}

func TestUploadVideo_PreservesDeclaredContainer(t *testing.T) {
	repo := &videoRepoStub{}
	h := StreamUploadVideoHandler(n{}, testSignerKey, repo, u{})

	payload := "data:video/quicktime;base64," + base64.StdEncoding.EncodeToString(minimalMP4())
	bt, err := json.Marshal(event.UploadVideoEvent{Video: payload})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(repo.stored), "data:video/quicktime;base64,"))
}

func TestUploadVideo_RejectsNonVideoDataURL(t *testing.T) {
	h := StreamUploadVideoHandler(n{}, testSignerKey, &videoRepoStub{}, u{})

	payload := "data:text/html;base64," + base64.StdEncoding.EncodeToString(minimalMP4())
	bt, err := json.Marshal(event.UploadVideoEvent{Video: payload})
	assert.NoError(t, err)

	_, err = h(bt, s{})
	assert.ErrorIs(t, err, ErrUnsupportedVideo)
}

func TestStreamGetVideoHandler(t *testing.T) {
	remoteUsers := mediaUserDouble{users: map[string]domain.User{
		"remote": {Id: "remote", NodeId: remoteNodeID},
	}}

	t.Run("malformed payload", func(t *testing.T) {
		h := StreamGetVideoHandler(&mediaStreamerDouble{}, newVideoRepoDouble(), mediaUserDouble{})
		_, err := h([]byte("{"), nil)
		assert.Error(t, err)
	})

	t.Run("empty key is rejected", func(t *testing.T) {
		h := StreamGetVideoHandler(&mediaStreamerDouble{}, newVideoRepoDouble(), mediaUserDouble{})
		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: ownerID}), nil)
		assert.ErrorIs(t, err, ErrEmptyVideoKey)
	})

	t.Run("own missing video answers empty", func(t *testing.T) {
		h := StreamGetVideoHandler(&mediaStreamerDouble{}, newVideoRepoDouble(), mediaUserDouble{})
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: ownerID, Key: "gone"}), nil)
		require.NoError(t, err)
		assert.Equal(t, event.GetVideoResponse{File: ""}, out)
	})

	t.Run("empty payload with a storage error degrades to a placeholder", func(t *testing.T) {
		repo := newVideoRepoDouble()
		repo.getErr = errors.New("disk on fire")

		h := StreamGetVideoHandler(&mediaStreamerDouble{}, repo, mediaUserDouble{})
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: ownerID, Key: "clip"}), nil)
		require.NoError(t, err)
		assert.Equal(t, event.GetVideoResponse{File: ""}, out)
	})

	t.Run("storage error with partial data surfaces", func(t *testing.T) {
		repo := newVideoRepoDouble()
		repo.getErr = errors.New("disk on fire")
		repo.getPartial = "data:video/mp4;base64,TRUNCATED"

		h := StreamGetVideoHandler(&mediaStreamerDouble{}, repo, mediaUserDouble{})
		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: ownerID, Key: "clip"}), nil)
		assert.Error(t, err)
	})

	t.Run("deferred own video withholds bytes but reports size", func(t *testing.T) {
		repo := newVideoRepoDouble()
		repo.videos[ownerID+"/clip"] = "data:video/mp4;base64,PAYLOAD"

		h := StreamGetVideoHandler(&mediaStreamerDouble{}, repo, mediaUserDouble{})
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: ownerID, Key: "clip", Deferred: true}), nil)
		require.NoError(t, err)

		resp := out.(event.GetVideoResponse)
		assert.Empty(t, resp.File)
		assert.True(t, resp.Deferred)
		assert.Equal(t, int64(len("data:video/mp4;base64,PAYLOAD")), resp.Size)
	})

	t.Run("unknown user falls back to cache", func(t *testing.T) {
		repo := newVideoRepoDouble()
		repo.videos["stranger/clip"] = "data:video/mp4;base64,CACHED"

		streamer := &mediaStreamerDouble{}
		h := StreamGetVideoHandler(streamer, repo, mediaUserDouble{})
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "stranger", Key: "clip"}), nil)
		require.NoError(t, err)
		assert.Equal(t, "data:video/mp4;base64,CACHED", out.(event.GetVideoResponse).File)
		assert.Empty(t, streamer.streamedTo)
	})

	t.Run("user lookup failure surfaces", func(t *testing.T) {
		h := StreamGetVideoHandler(&mediaStreamerDouble{}, newVideoRepoDouble(),
			mediaUserDouble{err: errors.New("db down")})
		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: "someone", Key: "clip"}), nil)
		assert.Error(t, err)
	})

	t.Run("own alias is not streamed to", func(t *testing.T) {
		streamer := &mediaStreamerDouble{}
		users := mediaUserDouble{users: map[string]domain.User{
			"alias": {Id: "alias", NodeId: selfNodeID},
		}}

		h := StreamGetVideoHandler(streamer, newVideoRepoDouble(), users)
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "alias", Key: "clip"}), nil)
		require.NoError(t, err)
		assert.Equal(t, event.GetVideoResponse{File: ""}, out)
		assert.Empty(t, streamer.streamedTo)
	})

	t.Run("deferred remote video does not hit the network", func(t *testing.T) {
		streamer := &mediaStreamerDouble{}
		h := StreamGetVideoHandler(streamer, newVideoRepoDouble(), remoteUsers)

		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip", Deferred: true}), nil)
		require.NoError(t, err)
		assert.Equal(t, event.GetVideoResponse{File: "", Deferred: true}, out)
		assert.Empty(t, streamer.streamedTo)
	})

	t.Run("offline peer degrades to an empty video", func(t *testing.T) {
		streamer := &mediaStreamerDouble{err: warpnet.ErrNodeIsOffline}
		h := StreamGetVideoHandler(streamer, newVideoRepoDouble(), remoteUsers)

		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip"}), nil)
		require.NoError(t, err)
		assert.Equal(t, event.GetVideoResponse{File: ""}, out)
	})

	t.Run("transport failure surfaces", func(t *testing.T) {
		streamer := &mediaStreamerDouble{err: errors.New("reset")}
		h := StreamGetVideoHandler(streamer, newVideoRepoDouble(), remoteUsers)

		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip"}), nil)
		assert.Error(t, err)
	})

	t.Run("garbage from the peer is rejected", func(t *testing.T) {
		streamer := &mediaStreamerDouble{response: []byte("not json")}
		h := StreamGetVideoHandler(streamer, newVideoRepoDouble(), remoteUsers)

		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip"}), nil)
		assert.Error(t, err)
	})

	t.Run("fetched foreign video is cached", func(t *testing.T) {
		file, key := videoWithMetadata(t, "remote")
		signerUsers := mediaUserDouble{users: map[string]domain.User{
			"remote": {Id: "remote", NodeId: testSignerID.String()},
		}}
		repo := newVideoRepoDouble()
		streamer := &mediaStreamerDouble{
			response: mustJSON(t, event.GetVideoResponse{File: file}),
		}

		h := StreamGetVideoHandler(streamer, repo, signerUsers)
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: key}), nil)
		require.NoError(t, err)

		assert.Equal(t, file, out.(event.GetVideoResponse).File)
		assert.Equal(t, domain.Base64Video(file), repo.foreignStored["remote/"+key])
	})

	t.Run("unattributable foreign video is refused", func(t *testing.T) {
		repo := newVideoRepoDouble()
		streamer := &mediaStreamerDouble{
			response: mustJSON(t, event.GetVideoResponse{File: "data:video/mp4;base64,REMOTE"}),
		}

		h := StreamGetVideoHandler(streamer, repo, remoteUsers)
		out, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip"}), nil)
		require.NoError(t, err)

		assert.Equal(t, event.GetVideoResponse{File: ""}, out)
		assert.Empty(t, repo.foreignStored)
	})

	t.Run("empty remote answer is not cached", func(t *testing.T) {
		repo := newVideoRepoDouble()
		streamer := &mediaStreamerDouble{response: mustJSON(t, event.GetVideoResponse{File: ""})}

		h := StreamGetVideoHandler(streamer, repo, remoteUsers)
		_, err := h(mustJSON(t, event.GetVideoEvent{UserId: "remote", Key: "clip"}), nil)
		require.NoError(t, err)
		assert.Empty(t, repo.foreignStored)
	})
}

func TestNewVideoResponse(t *testing.T) {
	video := domain.Base64Video("data:video/mp4;base64,ABC")

	full := newVideoResponse(video, false)
	assert.Equal(t, string(video), full.File)
	assert.Equal(t, int64(len(video)), full.Size)
	assert.False(t, full.Deferred)

	deferred := newVideoResponse(video, true)
	assert.Empty(t, deferred.File)
	assert.Equal(t, int64(len(video)), deferred.Size, "size must survive deferral for layout")
	assert.True(t, deferred.Deferred)

	empty := newVideoResponse("", false)
	assert.Empty(t, empty.File)
	assert.Zero(t, empty.Size)
}
