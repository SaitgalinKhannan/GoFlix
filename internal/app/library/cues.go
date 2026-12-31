package library

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// keyframes lists the times of all keyframes of a film, counted from its start.
// The picture can only be cut there without converting it.
func keyframes(ctx context.Context, f *File) ([]float64, error) {
	var times []float64
	var err error
	if strings.EqualFold(filepath.Ext(f.Path), ".mkv") {
		// Matroska keeps them in an index. Otherwise the whole file has to be read.
		times, err = matroskaCues(f.Path)
	}
	if err != nil || len(times) == 0 {
		times, err = scanKeyframes(ctx, f.Path)
	}
	if err != nil {
		return nil, err
	}
	for i := range times {
		times[i] = max(0, times[i]-f.Media.start)
	}
	slices.Sort(times)
	times = slices.Compact(times)
	if len(times) == 0 {
		return nil, errors.New("no keyframes found")
	}
	return times, nil
}

func scanKeyframes(ctx context.Context, path string) ([]float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-of", "csv=p=0",
		"-select_streams", "v:0", "-show_entries", "packet=pts_time,flags", path).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	var times []float64
	for line := range strings.Lines(string(out)) {
		pts, flags, _ := strings.Cut(strings.TrimSpace(line), ",")
		if at, err := strconv.ParseFloat(pts, 64); err == nil && strings.HasPrefix(flags, "K") {
			times = append(times, at)
		}
	}
	return times, nil
}

// Matroska element IDs, see https://www.matroska.org/technical/elements.html.
const (
	mkvHeader       = 0x1A45DFA3
	mkvSegment      = 0x18538067
	mkvSeekHead     = 0x114D9B74
	mkvSeek         = 0x4DBB
	mkvSeekID       = 0x53AB
	mkvSeekPosition = 0x53AC
	mkvInfo         = 0x1549A966
	mkvScale        = 0x2AD7B1
	mkvTracks       = 0x1654AE6B
	mkvTrack        = 0xAE
	mkvTrackNumber  = 0xD7
	mkvTrackType    = 0x83
	mkvCluster      = 0x1F43B675
	mkvCues         = 0x1C53BB6B
	mkvCuePoint     = 0xBB
	mkvCueTime      = 0xB3
	mkvCueTrackPos  = 0xB7
	mkvCueTrack     = 0xF7

	mkvMaxElement = 64 << 20 // anything bigger is not an index
)

// matroskaCues reads the index of the first video track, in seconds.
func matroskaCues(path string) ([]float64, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	id, size, at, err := mkvElement(file, 0)
	if err != nil || id != mkvHeader {
		return nil, errors.New("not a Matroska file")
	}
	id, _, segment, err := mkvElement(file, at+size)
	if err != nil || id != mkvSegment {
		return nil, errors.New("no Matroska segment")
	}

	scale, track := uint64(1_000_000), uint64(0)
	var cues []byte
	places := map[uint64]int64{} // from the seek heads, relative to the segment
	read := func(id uint64, size, at int64) error {
		if size > mkvMaxElement {
			return errors.New("the index is too big")
		}
		data := make([]byte, size)
		if _, err := file.ReadAt(data, at); err != nil {
			return err
		}
		switch id {
		case mkvInfo:
			for id, value := range mkvChildren(data) {
				if id == mkvScale {
					scale = mkvUint(value)
				}
			}
		case mkvTracks:
			for id, value := range mkvChildren(data) {
				if id != mkvTrack || track != 0 {
					continue
				}
				var number, kind uint64
				for id, value := range mkvChildren(value) {
					switch id {
					case mkvTrackNumber:
						number = mkvUint(value)
					case mkvTrackType:
						kind = mkvUint(value)
					}
				}
				if kind == 1 {
					track = number
				}
			}
		case mkvSeekHead:
			for _, seek := range mkvChildren(data) {
				var target, position uint64
				for id, value := range mkvChildren(seek) {
					switch id {
					case mkvSeekID:
						target = mkvUint(value)
					case mkvSeekPosition:
						position = mkvUint(value)
					}
				}
				if _, known := places[target]; !known {
					places[target] = int64(position)
				}
			}
		case mkvCues:
			cues = data
		}
		return nil
	}

	// The head of the file, up to the film itself.
	for at := segment; ; {
		id, size, data, err := mkvElement(file, at)
		if err != nil || id == mkvCluster {
			break
		}
		switch id {
		case mkvInfo, mkvTracks, mkvSeekHead, mkvCues:
			if err := read(id, size, data); err != nil {
				return nil, err
			}
		}
		at = data + size
	}
	// The rest is usually at the end; a second seek head may tell where.
	for _, want := range []uint64{mkvSeekHead, mkvCues} {
		place, ok := places[want]
		if !ok || want == mkvCues && cues != nil {
			continue
		}
		id, size, data, err := mkvElement(file, segment+place)
		if err != nil || id != want {
			continue
		}
		if err := read(id, size, data); err != nil {
			return nil, err
		}
	}
	if cues == nil || track == 0 {
		return nil, errors.New("no index of keyframes")
	}

	var times []float64
	for id, point := range mkvChildren(cues) {
		if id != mkvCuePoint {
			continue
		}
		var at uint64
		ours := false
		for id, value := range mkvChildren(point) {
			switch id {
			case mkvCueTime:
				at = mkvUint(value)
			case mkvCueTrackPos:
				for id, value := range mkvChildren(value) {
					ours = ours || id == mkvCueTrack && mkvUint(value) == track
				}
			}
		}
		if ours {
			times = append(times, float64(at)*float64(scale)/1e9)
		}
	}
	return times, nil
}

// mkvElement reads the header of the element at the given place and returns
// where its data is.
func mkvElement(r io.ReaderAt, at int64) (id uint64, size, data int64, err error) {
	head := bufio.NewReaderSize(io.NewSectionReader(r, at, 12), 16)
	id, idLength, err := mkvNumber(head, true)
	if err != nil {
		return 0, 0, 0, err
	}
	length, sizeLength, err := mkvNumber(head, false)
	if err != nil {
		return 0, 0, 0, err
	}
	if length > 1<<56-2 { // unknown length, as in a live recording
		if id != mkvSegment {
			return 0, 0, 0, errors.New("element of unknown length")
		}
		length = 0
	}
	return id, int64(length), at + int64(idLength+sizeLength), nil
}

// mkvNumber reads a number whose length is told by its first bits. IDs keep
// these bits.
func mkvNumber(r io.ByteReader, isID bool) (value uint64, length int, err error) {
	first, err := r.ReadByte()
	if err != nil {
		return 0, 0, err
	}
	length = 1
	for mask := byte(0x80); first&mask == 0; mask >>= 1 {
		if length++; length > 8 {
			return 0, 0, errors.New("broken Matroska number")
		}
	}
	value = uint64(first)
	if !isID {
		value &= 1<<(8-length) - 1
	}
	for range length - 1 {
		next, err := r.ReadByte()
		if err != nil {
			return 0, 0, err
		}
		value = value<<8 | uint64(next)
	}
	return value, length, nil
}

// mkvChildren iterates over the elements inside data and stops at damage.
func mkvChildren(data []byte) func(yield func(uint64, []byte) bool) {
	return func(yield func(uint64, []byte) bool) {
		for len(data) > 0 {
			r := strings.NewReader(string(data[:min(len(data), 12)]))
			id, idLength, err := mkvNumber(r, true)
			if err != nil {
				return
			}
			size, sizeLength, err := mkvNumber(r, false)
			if err != nil || size > uint64(len(data)-idLength-sizeLength) {
				return
			}
			start := idLength + sizeLength
			if !yield(id, data[start:start+int(size)]) {
				return
			}
			data = data[start+int(size):]
		}
	}
}

func mkvUint(data []byte) uint64 {
	var value uint64
	for _, b := range data {
		value = value<<8 | uint64(b)
	}
	return value
}
