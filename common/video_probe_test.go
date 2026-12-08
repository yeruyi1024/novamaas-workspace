package common

import (
	"bytes"
	"encoding/binary"
	"github.com/QuantumNous/new-api/internal/testmedia"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These small EBML elements all use a one-byte size.
func encodeEBMLElement(id []byte, payload []byte) []byte {
	return append(append(id, 0x80|byte(len(payload))), payload...)
}

func buildTestWebM(timestampScale uint64, duration float64, width, height uint16) []byte {
	ebmlHeader := encodeEBMLElement([]byte{0x1A, 0x45, 0xDF, 0xA3}, encodeEBMLElement([]byte{0x42, 0x82}, []byte("webm")))

	var tsBuf [4]byte
	binary.BigEndian.PutUint32(tsBuf[:], uint32(timestampScale))
	var durBuf [8]byte
	binary.BigEndian.PutUint64(durBuf[:], math.Float64bits(duration))
	infoPayload := append(
		encodeEBMLElement([]byte{0x2A, 0xD7, 0xB1}, tsBuf[:]),
		encodeEBMLElement([]byte{0x44, 0x89}, durBuf[:])...,
	)
	infoElem := encodeEBMLElement([]byte{0x15, 0x49, 0xA9, 0x66}, infoPayload)

	var wBuf, hBuf [2]byte
	binary.BigEndian.PutUint16(wBuf[:], width)
	binary.BigEndian.PutUint16(hBuf[:], height)
	videoPayload := append(
		encodeEBMLElement([]byte{0xB0}, wBuf[:]),
		encodeEBMLElement([]byte{0xBA}, hBuf[:])...,
	)
	trackEntry := encodeEBMLElement([]byte{0xAE}, encodeEBMLElement([]byte{0xE0}, videoPayload))
	tracksElem := encodeEBMLElement([]byte{0x16, 0x54, 0xAE, 0x6B}, trackEntry)

	segElem := encodeEBMLElement([]byte{0x18, 0x53, 0x80, 0x67}, append(infoElem, tracksElem...))
	return append(ebmlHeader, segElem...)
}

func TestProbeVideo(t *testing.T) {
	t.Run("faststart mp4 with fractional duration and dimensions", func(t *testing.T) {
		data := testmedia.MP4(1000, 5350, 0, 1280, 720, false, 1024)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "mp4", info.Container)
		assert.InDelta(t, 5.35, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1280), info.Width)
		assert.Equal(t, uint32(720), info.Height)
	})

	t.Run("tail moov mp4 seeks past large mdat", func(t *testing.T) {
		data := testmedia.MP4(600, 4500, 0, 1920, 1080, true, 128*1024)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "mp4", info.Container)
		assert.InDelta(t, 7.5, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1920), info.Width)
		assert.Equal(t, uint32(1080), info.Height)
	})

	t.Run("fragmented mp4 falls back to mehd duration", func(t *testing.T) {
		data := testmedia.MP4(1000, 0, 12450, 832, 480, false, 256)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.InDelta(t, 12.45, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(832), info.Width)
		assert.Equal(t, uint32(480), info.Height)
	})

	t.Run("webm container with timestamp scale and video dimensions", func(t *testing.T) {
		data := buildTestWebM(1_000_000, 6250.5, 1280, 720)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "webm", info.Container)
		assert.InDelta(t, 6.2505, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1280), info.Width)
		assert.Equal(t, uint32(720), info.Height)
	})

	t.Run("rejects absurd duration beyond MaxProbeVideoDurationSeconds", func(t *testing.T) {
		data := testmedia.MP4(1, 99999, 0, 1280, 720, false, 64)
		_, err := ProbeVideo(bytes.NewReader(data))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds maximum allowed")
	})

	t.Run("rejects non-video bytes", func(t *testing.T) {
		_, err := ProbeVideo(bytes.NewReader([]byte("<html>not a video</html>")))
		require.Error(t, err)
	})
}
