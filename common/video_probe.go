package common

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/abema/go-mp4"
)

const (
	// MaxProbeVideoDurationSeconds bounds probed video durations so malformed
	// media headers can never feed absurd multipliers into quota billing.
	MaxProbeVideoDurationSeconds = 3600.0
	maxEBMLProbeBytes            = 2 << 20 // 2 MiB
)

// VideoProbeInfo contains verified container-level metadata extracted from a video stream.
type VideoProbeInfo struct {
	DurationSeconds float64
	FPS             int
	Width           uint32
	Height          uint32
	Container       string
}

// AspectRatio returns the display ratio for the delivered video.
func (v VideoProbeInfo) AspectRatio() string {
	w, h := v.Width, v.Height
	if w == 0 || h == 0 {
		return ""
	}
	// HappyWan aligns 480P to even pixels (854x480 for 16:9).
	switch {
	case w == 854 && h == 480:
		return "16:9"
	case w == 480 && h == 854:
		return "9:16"
	}
	x, y := w, h
	for y != 0 {
		x, y = y, x%y
	}
	return fmt.Sprintf("%d:%d", w/x, h/x)
}

// ProbeVideo extracts duration and pixel dimensions from MP4/MOV or WebM/Matroska
// streams without external binaries.
func ProbeVideo(r io.ReadSeeker) (VideoProbeInfo, error) {
	if r == nil {
		return VideoProbeInfo{}, errors.New("video reader is nil")
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return VideoProbeInfo{}, fmt.Errorf("seek video header: %w", err)
	}
	var head [16]byte
	n, err := io.ReadFull(r, head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return VideoProbeInfo{}, fmt.Errorf("read video header: %w", err)
	}
	if n < 8 {
		return VideoProbeInfo{}, errors.New("video data too short")
	}

	var info VideoProbeInfo
	switch {
	case n >= 4 && binary.BigEndian.Uint32(head[0:4]) == 0x1A45DFA3:
		info, err = probeEBMLVideo(r)
	case looksLikeISOBMFF(head[:n]):
		info, err = probeISOBMFFVideo(r)
	default:
		return VideoProbeInfo{}, errors.New("unsupported video container format")
	}
	if err != nil {
		return VideoProbeInfo{}, err
	}
	if err := validateProbedDuration(info.DurationSeconds); err != nil {
		return VideoProbeInfo{}, err
	}
	return info, nil
}

func validateProbedDuration(seconds float64) error {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return fmt.Errorf("invalid probed video duration: %v", seconds)
	}
	if seconds > MaxProbeVideoDurationSeconds {
		return fmt.Errorf("probed video duration %.3fs exceeds maximum allowed %.0fs", seconds, MaxProbeVideoDurationSeconds)
	}
	return nil
}

func looksLikeISOBMFF(head []byte) bool {
	if len(head) < 8 {
		return false
	}
	switch string(head[4:8]) {
	case "ftyp", "moov", "mdat", "wide", "free", "skip", "pnot":
		return true
	default:
		return false
	}
}

func probeISOBMFFVideo(r io.ReadSeeker) (VideoProbeInfo, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return VideoProbeInfo{}, fmt.Errorf("seek mp4 start: %w", err)
	}

	var (
		mvhdTimescale  uint32
		mvhdDuration   uint64
		mehdDuration   uint64
		maxMdhdSec     float64
		width          uint32
		height         uint32
		foundMoov      bool
		videoTrack     bool
		trackTimescale uint32
		fps            int
	)

	errMoovDone := errors.New("moov_done")
	_, err := mp4.ReadBoxStructure(r, func(h *mp4.ReadHandle) (any, error) {
		boxType := h.BoxInfo.Type
		// Descending into sample tables must never affect movie/track
		// duration or dimensions, including on malformed nested boxes.
		if len(h.Path) > 1 {
			parent := h.Path[len(h.Path)-2]
			if (parent == mp4.BoxTypeMinf() && boxType != mp4.BoxTypeStbl()) ||
				(parent == mp4.BoxTypeStbl() && boxType != mp4.BoxTypeStts()) {
				return nil, nil
			}
		}
		switch boxType {
		case mp4.BoxTypeMoov():
			foundMoov = true
			if _, expErr := h.Expand(); expErr != nil {
				return nil, expErr
			}
			return nil, errMoovDone
		case mp4.BoxTypeTrak():
			videoTrack, trackTimescale = false, 0
			return h.Expand()
		case mp4.BoxTypeMinf(), mp4.BoxTypeStbl():
			// Timing metadata is optional. A damaged timing table must not
			// invalidate the container duration used for settlement.
			if videoTrack && trackTimescale > 0 {
				_, _ = h.Expand()
			}
		case mp4.BoxTypeStts():
			// A single sample delta describes constant-rate video. Never
			// infer FPS from the rounded movie duration or an audio track.
			if !videoTrack || len(h.Path) != 6 || h.BoxInfo.Size != h.BoxInfo.HeaderSize+16 {
				break
			}
			var buf bytes.Buffer
			if n, err := h.ReadData(&buf); err == nil && n == 16 {
				b := buf.Bytes()
				delta := binary.BigEndian.Uint32(b[12:])
				if binary.BigEndian.Uint32(b[4:]) == 1 && binary.BigEndian.Uint32(b[8:]) > 0 &&
					delta > 0 && trackTimescale%delta == 0 && trackTimescale/delta <= 240 {
					fps = int(trackTimescale / delta)
				}
			}
		case mp4.BoxTypeMvex(), mp4.BoxTypeMdia():
			return h.Expand()
		case mp4.BoxTypeMvhd():
			payload, _, decErr := h.ReadPayload()
			if decErr != nil {
				return nil, decErr
			}
			if mvhd, ok := payload.(*mp4.Mvhd); ok {
				mvhdTimescale = mvhd.Timescale
				mvhdDuration = mvhd.GetDuration()
			}
		case mp4.BoxTypeMehd():
			payload, _, decErr := h.ReadPayload()
			if decErr != nil {
				return nil, decErr
			}
			if mehd, ok := payload.(*mp4.Mehd); ok {
				mehdDuration = mehd.GetFragmentDuration()
			}
		case mp4.BoxTypeMdhd():
			payload, _, decErr := h.ReadPayload()
			if decErr != nil {
				return nil, decErr
			}
			if mdhd, ok := payload.(*mp4.Mdhd); ok && mdhd.Timescale > 0 {
				trackTimescale = mdhd.Timescale
				sec := float64(mdhd.GetDuration()) / float64(mdhd.Timescale)
				if sec > maxMdhdSec {
					maxMdhdSec = sec
				}
			}
		case mp4.BoxTypeTkhd():
			payload, _, decErr := h.ReadPayload()
			if decErr != nil {
				return nil, decErr
			}
			if tkhd, ok := payload.(*mp4.Tkhd); ok {
				w := uint32(tkhd.GetWidthInt())
				hVal := uint32(tkhd.GetHeightInt())
				if w > 0 && hVal > 0 && uint64(w)*uint64(hVal) > uint64(width)*uint64(height) {
					videoTrack, fps = true, 0
					width = w
					height = hVal
				}
			}
		}
		return nil, nil
	})
	if err != nil && !errors.Is(err, errMoovDone) {
		return VideoProbeInfo{}, fmt.Errorf("parse mp4/mov container: %w", err)
	}
	if !foundMoov {
		return VideoProbeInfo{}, errors.New("mp4/mov container missing moov box")
	}

	var duration float64
	if mvhdTimescale > 0 {
		if mvhdDuration > 0 {
			duration = float64(mvhdDuration) / float64(mvhdTimescale)
		} else if mehdDuration > 0 {
			duration = float64(mehdDuration) / float64(mvhdTimescale)
		}
	}
	if duration <= 0 && maxMdhdSec > 0 {
		duration = maxMdhdSec
	}
	if duration <= 0 {
		return VideoProbeInfo{}, errors.New("mp4/mov container missing valid duration")
	}
	return VideoProbeInfo{
		DurationSeconds: duration,
		Width:           width,
		Height:          height,
		Container:       "mp4",
		FPS:             fps,
	}, nil
}

// probeEBMLVideo parses WebM / Matroska Segment Info & Video Track dimensions.
func probeEBMLVideo(r io.ReadSeeker) (VideoProbeInfo, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return VideoProbeInfo{}, fmt.Errorf("seek webm start: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEBMLProbeBytes))
	if err != nil {
		return VideoProbeInfo{}, fmt.Errorf("read webm header: %w", err)
	}
	if len(data) < 8 || !bytes.Equal(data[0:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		return VideoProbeInfo{}, errors.New("invalid webm/ebml header")
	}

	const (
		ebmlIDSegment        uint32 = 0x18538067
		ebmlIDInfo           uint32 = 0x1549A966
		ebmlIDTimestampScale uint32 = 0x2AD7B1
		ebmlIDDuration       uint32 = 0x4489
		ebmlIDTracks         uint32 = 0x1654AE6B
		ebmlIDTrackEntry     uint32 = 0xAE
		ebmlIDVideo          uint32 = 0xE0
		ebmlIDPixelWidth     uint32 = 0xB0
		ebmlIDPixelHeight    uint32 = 0xBA
		ebmlIDCluster        uint32 = 0x1F43B675
	)

	pos := 0
	var (
		timestampScale uint64 = 1_000_000 // Matroska default: 1ms in nanoseconds
		rawDuration    float64
		hasDuration    bool
		width          uint32
		height         uint32
	)

	// Walk top-level elements to locate Segment.
	for pos < len(data) {
		id, nID, ok := readEBMLID(data[pos:])
		if !ok {
			break
		}
		pos += nID
		size, nSize, unknownSize, ok := readEBMLSize(data[pos:])
		if !ok {
			break
		}
		pos += nSize

		if id == ebmlIDSegment {
			segEnd := len(data)
			if !unknownSize && size < uint64(len(data)-pos) {
				segEnd = pos + int(size)
			}
			// Walk Segment children until Info (and optionally Tracks) are parsed or Cluster starts.
			for pos < segEnd {
				childID, cnID, ok := readEBMLID(data[pos:segEnd])
				if !ok {
					break
				}
				pos += cnID
				childSize, cnSize, childUnknown, ok := readEBMLSize(data[pos:segEnd])
				if !ok {
					break
				}
				pos += cnSize
				if childID == ebmlIDCluster {
					break
				}
				if childUnknown || childSize > uint64(segEnd-pos) {
					break
				}
				childData := data[pos : pos+int(childSize)]
				pos += int(childSize)

				switch childID {
				case ebmlIDInfo:
					if ts, dur, okDur := parseEBMLInfo(childData, ebmlIDTimestampScale, ebmlIDDuration); okDur {
						if ts > 0 {
							timestampScale = ts
						}
						rawDuration = dur
						hasDuration = true
					}
				case ebmlIDTracks:
					w, h := parseEBMLTracksVideoSize(childData, ebmlIDTrackEntry, ebmlIDVideo, ebmlIDPixelWidth, ebmlIDPixelHeight)
					if w > 0 && h > 0 {
						width, height = w, h
					}
				}
				if hasDuration && width > 0 && height > 0 {
					break
				}
			}
			break
		}

		if unknownSize || size > uint64(len(data)-pos) {
			break
		}
		pos += int(size)
	}

	if !hasDuration || rawDuration <= 0 {
		return VideoProbeInfo{}, errors.New("webm container missing duration")
	}
	durationSec := rawDuration * float64(timestampScale) / 1e9
	return VideoProbeInfo{
		DurationSeconds: durationSec,
		Width:           width,
		Height:          height,
		Container:       "webm",
	}, nil
}

func parseEBMLInfo(data []byte, tsID, durID uint32) (uint64, float64, bool) {
	pos := 0
	var ts uint64
	var dur float64
	var hasDur bool
	for pos < len(data) {
		id, nID, ok := readEBMLID(data[pos:])
		if !ok {
			break
		}
		pos += nID
		size, nSize, unknown, ok := readEBMLSize(data[pos:])
		if !ok || unknown || size > uint64(len(data)-pos) {
			break
		}
		pos += nSize
		payload := data[pos : pos+int(size)]
		pos += int(size)
		switch id {
		case tsID:
			ts = readEBMLUint(payload)
		case durID:
			if v, ok := readEBMLFloat(payload); ok {
				dur = v
				hasDur = true
			}
		}
	}
	return ts, dur, hasDur
}

func parseEBMLTracksVideoSize(data []byte, entryID, videoID, wID, hID uint32) (uint32, uint32) {
	pos := 0
	for pos < len(data) {
		id, nID, ok := readEBMLID(data[pos:])
		if !ok {
			break
		}
		pos += nID
		size, nSize, unknown, ok := readEBMLSize(data[pos:])
		if !ok || unknown || size > uint64(len(data)-pos) {
			break
		}
		pos += nSize
		entryData := data[pos : pos+int(size)]
		pos += int(size)
		if id != entryID {
			continue
		}
		epos := 0
		for epos < len(entryData) {
			subID, snID, ok := readEBMLID(entryData[epos:])
			if !ok {
				break
			}
			epos += snID
			subSize, snSize, subUnknown, ok := readEBMLSize(entryData[epos:])
			if !ok || subUnknown || subSize > uint64(len(entryData)-epos) {
				break
			}
			epos += snSize
			subData := entryData[epos : epos+int(subSize)]
			epos += int(subSize)
			if subID != videoID {
				continue
			}
			var w, h uint32
			vpos := 0
			for vpos < len(subData) {
				vidID, vnID, ok := readEBMLID(subData[vpos:])
				if !ok {
					break
				}
				vpos += vnID
				vidSize, vnSize, vidUnknown, ok := readEBMLSize(subData[vpos:])
				if !ok || vidUnknown || vidSize > uint64(len(subData)-vpos) {
					break
				}
				vpos += vnSize
				val := subData[vpos : vpos+int(vidSize)]
				vpos += int(vidSize)
				if vidID == wID {
					w = uint32(readEBMLUint(val))
				} else if vidID == hID {
					h = uint32(readEBMLUint(val))
				}
			}
			if w > 0 && h > 0 {
				return w, h
			}
		}
	}
	return 0, 0
}

func readEBMLID(b []byte) (uint32, int, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	var length int
	for mask := byte(0x80); mask != 0; mask >>= 1 {
		length++
		if b[0]&mask != 0 {
			break
		}
	}
	if length == 0 || length > 4 || len(b) < length {
		return 0, 0, false
	}
	var id uint32
	for i := 0; i < length; i++ {
		id = (id << 8) | uint32(b[i])
	}
	return id, length, true
}

func readEBMLSize(b []byte) (uint64, int, bool, bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false, false
	}
	var length int
	var mask byte
	for mask = 0x80; mask != 0; mask >>= 1 {
		length++
		if b[0]&mask != 0 {
			break
		}
	}
	if length == 0 || length > 8 || len(b) < length {
		return 0, 0, false, false
	}
	val := uint64(b[0] &^ mask)
	allOnes := uint64(mask - 1)
	for i := 1; i < length; i++ {
		val = (val << 8) | uint64(b[i])
		allOnes = (allOnes << 8) | 0xFF
	}
	return val, length, val == allOnes, true
}

func readEBMLUint(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = (v << 8) | uint64(c)
	}
	return v
}

func readEBMLFloat(b []byte) (float64, bool) {
	switch len(b) {
	case 4:
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), true
	case 8:
		return math.Float64frombits(binary.BigEndian.Uint64(b)), true
	default:
		return 0, false
	}
}
