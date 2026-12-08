package common

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"testing"

	"github.com/abema/go-mp4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memWriteSeeker struct {
	buf []byte
	pos int64
}

func (m *memWriteSeeker) Write(p []byte) (int, error) {
	end := m.pos + int64(len(p))
	if end > int64(len(m.buf)) {
		grown := make([]byte, end)
		copy(grown, m.buf)
		m.buf = grown
	}
	copy(m.buf[m.pos:], p)
	m.pos = end
	return len(p), nil
}

func (m *memWriteSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = m.pos + offset
	case io.SeekEnd:
		next = int64(len(m.buf)) + offset
	}
	m.pos = next
	return m.pos, nil
}

func buildTestMP4(t *testing.T, timescale uint32, duration uint32, mehdDuration uint32, width, height uint16, tailMoov bool, mdatSize int) []byte {
	t.Helper()
	var buf memWriteSeeker
	w := mp4.NewWriter(&buf)

	writeBox := func(boxType mp4.BoxType, payload mp4.IBox) {
		_, err := w.StartBox(&mp4.BoxInfo{Type: boxType})
		require.NoError(t, err)
		if payload != nil {
			_, err = mp4.Marshal(w, payload, mp4.Context{})
			require.NoError(t, err)
		}
		_, err = w.EndBox()
		require.NoError(t, err)
	}

	writeFtyp := func() {
		writeBox(mp4.BoxTypeFtyp(), &mp4.Ftyp{
			MajorBrand:   [4]byte{'i', 's', 'o', 'm'},
			MinorVersion: 512,
			CompatibleBrands: []mp4.CompatibleBrandElem{
				{CompatibleBrand: [4]byte{'i', 's', 'o', 'm'}},
				{CompatibleBrand: [4]byte{'m', 'p', '4', '1'}},
			},
		})
	}

	writeMdat := func() {
		_, err := w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeMdat()})
		require.NoError(t, err)
		if mdatSize > 0 {
			_, err = w.Write(bytes.Repeat([]byte{0xAA}, mdatSize))
			require.NoError(t, err)
		}
		_, err = w.EndBox()
		require.NoError(t, err)
	}

	writeMoov := func() {
		_, err := w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeMoov()})
		require.NoError(t, err)

		writeBox(mp4.BoxTypeMvhd(), &mp4.Mvhd{
			Timescale: timescale,
			DurationV0: duration,
			Rate:      0x00010000,
			Volume:    0x0100,
			Matrix:    [9]int32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000},
			NextTrackID: 2,
		})

		if mehdDuration > 0 {
			_, err = w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeMvex()})
			require.NoError(t, err)
			writeBox(mp4.BoxTypeMehd(), &mp4.Mehd{
				FragmentDurationV0: mehdDuration,
			})
			_, err = w.EndBox()
			require.NoError(t, err)
		}

		_, err = w.StartBox(&mp4.BoxInfo{Type: mp4.BoxTypeTrak()})
		require.NoError(t, err)
		writeBox(mp4.BoxTypeTkhd(), &mp4.Tkhd{
			TrackID:    1,
			DurationV0: duration,
			Matrix:     [9]int32{0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000},
			Width:      uint32(width) << 16,
			Height:     uint32(height) << 16,
		})
		_, err = w.EndBox()
		require.NoError(t, err)

		_, err = w.EndBox()
		require.NoError(t, err)
	}

	writeFtyp()
	if tailMoov {
		writeMdat()
		writeMoov()
	} else {
		writeMoov()
		writeMdat()
	}
	return buf.buf
}

func encodeEBMLVintSize(size uint64) []byte {
	switch {
	case size < 0x7F:
		return []byte{byte(0x80 | size)}
	case size < 0x3FFF:
		return []byte{byte(0x40 | (size >> 8)), byte(size)}
	default:
		return []byte{byte(0x20 | (size >> 16)), byte(size >> 8), byte(size)}
	}
}

func encodeEBMLElement(id []byte, payload []byte) []byte {
	var out bytes.Buffer
	out.Write(id)
	out.Write(encodeEBMLVintSize(uint64(len(payload))))
	out.Write(payload)
	return out.Bytes()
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
		data := buildTestMP4(t, 1000, 5350, 0, 1280, 720, false, 1024)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "mp4", info.Container)
		assert.InDelta(t, 5.35, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1280), info.Width)
		assert.Equal(t, uint32(720), info.Height)
	})

	t.Run("tail moov mp4 seeks past large mdat", func(t *testing.T) {
		data := buildTestMP4(t, 600, 4500, 0, 1920, 1080, true, 128*1024)
		info, err := ProbeVideo(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "mp4", info.Container)
		assert.InDelta(t, 7.5, info.DurationSeconds, 1e-6)
		assert.Equal(t, uint32(1920), info.Width)
		assert.Equal(t, uint32(1080), info.Height)
	})

	t.Run("fragmented mp4 falls back to mehd duration", func(t *testing.T) {
		data := buildTestMP4(t, 1000, 0, 12450, 832, 480, false, 256)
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
		data := buildTestMP4(t, 1, 99999, 0, 1280, 720, false, 64)
		_, err := ProbeVideo(bytes.NewReader(data))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exceeds maximum allowed")
	})

	t.Run("rejects non-video bytes", func(t *testing.T) {
		_, err := ProbeVideo(bytes.NewReader([]byte("<html>not a video</html>")))
		require.Error(t, err)
	})
}
