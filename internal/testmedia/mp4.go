// Package testmedia builds small deterministic fixtures for media tests.
package testmedia

import (
	"bytes"
	"encoding/binary"
)

// MP4 builds a metadata-only MP4 fixture with an optional padded mdat box.
// Passing a fragment duration exercises the fallback when mvhd has no duration.
func MP4(timescale, duration, fragment uint32, width, height uint16, tailMoov bool, mdatSize int) []byte {
	return mp4Fixture(timescale, duration, fragment, width, height, tailMoov, mdatSize, nil)
}

// ConstantRateMP4 includes a video timing table independent of the movie clock.
func ConstantRateMP4(ms uint32, width, height uint16, frames, fps uint32) []byte {
	mdhd := make([]byte, 24)
	binary.BigEndian.PutUint32(mdhd[12:], fps*512)
	binary.BigEndian.PutUint32(mdhd[16:], frames*512)
	stts := make([]byte, 16)
	binary.BigEndian.PutUint32(stts[4:], 1)
	binary.BigEndian.PutUint32(stts[8:], frames)
	binary.BigEndian.PutUint32(stts[12:], 512)
	mdia := mp4Box("mdia", append(mp4Box("mdhd", mdhd), mp4Box("minf", mp4Box("stbl", mp4Box("stts", stts)))...))
	return mp4Fixture(1000, ms, 0, width, height, false, 0, mdia)
}

func mp4Fixture(timescale, duration, fragment uint32, width, height uint16, tailMoov bool, mdatSize int, media []byte) []byte {
	ftyp := mp4Box("ftyp", []byte("isom\x00\x00\x02\x00isom"))
	mvhd := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhd[12:], timescale)
	binary.BigEndian.PutUint32(mvhd[16:], duration)

	tkhd := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhd[12:], 1)
	binary.BigEndian.PutUint32(tkhd[20:], duration)
	binary.BigEndian.PutUint32(tkhd[76:], uint32(width)<<16)
	binary.BigEndian.PutUint32(tkhd[80:], uint32(height)<<16)

	moov := bytes.Join([][]byte{mp4Box("mvhd", mvhd), mp4Box("trak", append(mp4Box("tkhd", tkhd), media...))}, nil)
	if fragment > 0 {
		mehd := make([]byte, 8)
		binary.BigEndian.PutUint32(mehd[4:], fragment)
		moov = append(moov, mp4Box("mvex", mp4Box("mehd", mehd))...)
	}
	moov = mp4Box("moov", moov)
	if mdatSize == 0 {
		return append(ftyp, moov...)
	}
	mdat := mp4Box("mdat", make([]byte, mdatSize))
	if tailMoov {
		return append(append(ftyp, mdat...), moov...)
	}
	return append(append(ftyp, moov...), mdat...)
}

func mp4Box(kind string, payload []byte) []byte {
	data := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(data, uint32(len(data)))
	copy(data[4:8], kind)
	copy(data[8:], payload)
	return data
}
