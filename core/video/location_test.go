//nolint:all
package video

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/require"
)

func xyzBox(value string) []byte {
	return buildBox("\xa9xyz", []byte{0, byte(len(value)), 0x15, 0xc7}, []byte(value))
}

func appleMetaBox(key, value string) []byte {
	keys := binary.BigEndian.AppendUint32(make([]byte, 4), 2)
	for _, k := range []string{"com.apple.quicktime.make", key} {
		keys = binary.BigEndian.AppendUint32(keys, uint32(8+len(k)))
		keys = append(append(keys, "mdta"...), k...)
	}
	index := binary.BigEndian.AppendUint32(nil, 2)
	item := buildBox(string(index), buildBox("data", make([]byte, 8), []byte(value)))
	return buildBox("meta", buildBox("hdlr", make([]byte, 24)), buildBox("keys", keys), buildBox("ilst", item))
}

func TestLocation(t *testing.T) {
	t.Run("android user data", func(t *testing.T) {
		file := concatBoxes(minimalMP4(), buildBox("moov", buildBox("mvhd", make([]byte, 12)), buildBox("udta", xyzBox("+41.7151+044.8271/"))))
		lat, lon, err := Location(file)
		require.NoError(t, err)
		require.InDelta(t, 41.7151, lat, 1e-9)
		require.InDelta(t, 44.8271, lon, 1e-9)
	})

	t.Run("apple metadata keys", func(t *testing.T) {
		file := concatBoxes(minimalMP4(), buildBox("moov", appleMetaBox("com.apple.quicktime.location.ISO6709", "-33.8688+151.2093+012.000/")))
		lat, lon, err := Location(file)
		require.NoError(t, err)
		require.InDelta(t, -33.8688, lat, 1e-9)
		require.InDelta(t, 151.2093, lon, 1e-9)
	})

	for name, file := range map[string][]byte{
		"no moov":          minimalMP4(),
		"no location":      concatBoxes(minimalMP4(), moovBox()),
		"other apple keys": concatBoxes(minimalMP4(), buildBox("moov", appleMetaBox("com.apple.quicktime.model", "+41.7151+044.8271/"))),
		"garbled":          concatBoxes(minimalMP4(), buildBox("moov", buildBox("udta", xyzBox("41.7151,44.8271")))),
		"out of range":     concatBoxes(minimalMP4(), buildBox("moov", buildBox("udta", xyzBox("+95.0000+044.8271/")))),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Location(file)
			require.ErrorIs(t, err, ErrNoLocation)
		})
	}
}

func TestHideLocation(t *testing.T) {
	mdat := buildBox("mdat", []byte("CHNK"))
	file := concatBoxes(minimalMP4(), buildBox("moov",
		buildBox("mvhd", make([]byte, 12)),
		buildBox("udta", xyzBox("+41.7151+044.8271/"), buildBox("loci", []byte("Tbilisi")), buildBox("\xa9too", []byte("Lavf"))),
		appleMetaBox("com.apple.quicktime.location.ISO6709", "-33.8688+151.2093+012.000/"),
	), mdat)
	size := len(file)

	require.NoError(t, HideLocation(file))

	require.Len(t, file, size)
	_, _, err := Location(file)
	require.ErrorIs(t, err, ErrNoLocation)
	require.NotContains(t, string(file), "+41.7151")
	require.NotContains(t, string(file), "151.2093")
	require.NotContains(t, string(file), "Tbilisi")
	require.Contains(t, string(file), "\xa9tooLavf")
	require.Equal(t, mdat, file[size-len(mdat):])

	_, err = walkBoxes(childPayload(childPayload(file, moovType), udtaType))
	require.NoError(t, err)
}
