package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Media describes what ffprobe found inside a video file.
type Media struct {
	Duration float64 // seconds, 0 when unknown
	Height   int
	Width    int
	HDR      bool
	Video    string
	Audio    []AudioTrack
	videoOK  bool    // the TV decodes the video as is
	rate     float64 // of the whole file, Mbit/s
	start    float64 // time of the first frame or sound
	deep     bool    // more than 8 bits per color
}

// AudioTrack is one audio stream; its position in Media.Audio is its number
// both for ffmpeg ("0:a:N") and for the TV player.
type AudioTrack struct {
	Codec    string
	Language string
	Title    string
	Channels int
	Default  bool
	Playable bool // the TV decodes this codec
}

// Codecs a 2020 Samsung TV decodes inside a video file. DTS and TrueHD are
// deliberately missing: Samsung dropped DTS from its TVs.
var (
	tvVideo = map[string]bool{
		"h264": true, "hevc": true, "vp9": true, "av1": true, "vp8": true,
		"mpeg4": true, "mpeg2video": true, "mpeg1video": true, "vc1": true, "wmv3": true,
	}
	tvAudio = map[string]bool{
		"aac": true, "ac3": true, "eac3": true, "mp3": true, "mp2": true,
		"opus": true, "vorbis": true, "pcm_s16le": true, "wmav2": true,
	}
)

// Quality is a short badge such as "4K HDR", empty for standard definition.
func (m *Media) Quality() string {
	var q string
	switch {
	case m == nil:
		return ""
	case m.Width >= 3200 || m.Height >= 1800:
		q = "4K"
	case m.Width >= 1800 || m.Height >= 1000:
		q = "Full HD"
	case m.Width >= 1200 || m.Height >= 700:
		q = "HD"
	}
	if m.HDR {
		q = strings.TrimSpace(q + " HDR")
	}
	return q
}

// copyable tells whether browsers can show the picture without converting it.
func (m *Media) copyable() bool {
	return m.Video == "hevc" || m.Video == "h264" && !m.deep
}

// browserType describes the picture the way browsers are asked about it.
func (m *Media) browserType() string {
	codec := "avc1.640028"
	switch {
	case m.Video == "hevc" && m.deep:
		codec = "hvc1.2.4.L153.B0"
	case m.Video == "hevc":
		codec = "hvc1.1.6.L153.B0"
	case m.Width > 1920:
		codec = "avc1.640033"
	}
	return `video/mp4; codecs="` + codec + `"`
}

// tvTrack is the place of an audio track in the TV's own list, which leaves out
// formats it does not know, such as DTS.
func (m *Media) tvTrack(audio int) int {
	place := 0
	for _, track := range m.Audio[:min(audio, len(m.Audio))] {
		if tvAudio[track.Codec] {
			place++
		}
	}
	return place
}

// pickAudio returns the track to play: the preferred language first, then the
// track the file marks as default. Commentary tracks are the last resort.
func (m *Media) pickAudio(language string) int {
	best, bestScore := 0, -1
	for i, track := range m.Audio {
		score := 0
		if !strings.Contains(strings.ToLower(track.Title), "comment") {
			score += 8
		}
		if language != "" && track.Language == language {
			score += 4
		}
		if track.Default {
			score += 2
		}
		if track.Playable {
			score++
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	return best
}

func probe(ctx context.Context, path string) (*Media, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-of", "json",
		"-show_entries", "format=duration,start_time,bit_rate:stream=codec_type,codec_name,pix_fmt,width,height,color_transfer,channels:stream_tags=language,title:stream_disposition=default,attached_pic",
		path).Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %w", err)
	}
	return parseProbe(out)
}

func parseProbe(out []byte) (*Media, error) {
	var data struct {
		Format struct {
			Duration string `json:"duration"`
			Start    string `json:"start_time"`
			BitRate  string `json:"bit_rate"`
		} `json:"format"`
		Streams []struct {
			Type     string `json:"codec_type"`
			Codec    string `json:"codec_name"`
			PixFmt   string `json:"pix_fmt"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			Transfer string `json:"color_transfer"`
			Channels int    `json:"channels"`
			Tags     struct {
				Language string `json:"language"`
				Title    string `json:"title"`
			} `json:"tags"`
			Disposition struct {
				Default int `json:"default"`
				Picture int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return nil, fmt.Errorf("parse ffprobe output: %w", err)
	}

	media := &Media{}
	media.Duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	media.start, _ = strconv.ParseFloat(data.Format.Start, 64)
	media.rate, _ = strconv.ParseFloat(data.Format.BitRate, 64)
	media.rate /= 1e6
	for _, s := range data.Streams {
		switch {
		case s.Type == "video" && media.Video == "" && s.Disposition.Picture == 0:
			media.Video = s.Codec
			media.Width, media.Height = s.Width, s.Height
			media.HDR = s.Transfer == "smpte2084" || s.Transfer == "arib-std-b67"
			media.deep = strings.Contains(s.PixFmt, "10") || strings.Contains(s.PixFmt, "12")
			// TVs decode 10-bit HEVC but not 10-bit H.264.
			media.videoOK = tvVideo[s.Codec] && !(s.Codec == "h264" && media.deep)
		case s.Type == "audio":
			media.Audio = append(media.Audio, AudioTrack{
				Codec:    s.Codec,
				Language: s.Tags.Language,
				Title:    s.Tags.Title,
				Channels: s.Channels,
				Default:  s.Disposition.Default == 1,
				// For AAC 7.1 the TV cannot even name the sample rate.
				Playable: tvAudio[s.Codec] && !(s.Codec == "aac" && s.Channels > 6),
			})
		}
	}
	if media.Video == "" {
		return nil, errors.New("no video stream")
	}
	return media, nil
}

// Keyframe returns the time of the last keyframe at or before the given second.
// A copied video stream can only start there.
func Keyframe(ctx context.Context, path string, at float64) float64 {
	if at <= 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-of", "csv=p=0",
		"-select_streams", "v:0", "-show_entries", "packet=pts_time",
		"-read_intervals", fmt.Sprintf("%.3f%%+#1", at), path).Output()
	if err != nil {
		return at
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	pts, err := strconv.ParseFloat(strings.Trim(line, ", \r"), 64)
	if err != nil || pts < 0 || pts > at {
		return at
	}
	return pts
}

// ConvertOptions selects what Convert sends to the TV.
type ConvertOptions struct {
	Audio int     // audio track number
	Start float64 // seconds
	Video bool    // re-encode the picture too, not only the sound
}

// Convert streams a file as MPEG-TS with AC-3 sound. The picture is copied
// untouched unless asked otherwise. ffmpeg is paced by the reader: when the TV
// pauses, the pipe fills up and the conversion waits.
func Convert(ctx context.Context, w io.Writer, path string, opt ConvertOptions) error {
	args := []string{"-v", "error", "-nostdin"}
	if opt.Start > 0 {
		args = append(args, "-noaccurate_seek", "-ss", strconv.FormatFloat(opt.Start, 'f', 3, 64))
	}
	args = append(args, "-i", path, "-map", "0:v:0", "-map", fmt.Sprintf("0:a:%d?", opt.Audio))
	if opt.Video {
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-crf", "21",
			"-pix_fmt", "yuv420p", "-vf", "scale='min(1920,iw)':-2")
	} else {
		args = append(args, "-c:v", "copy")
	}
	args = append(args, "-c:a", "ac3", "-b:a", "640k",
		"-muxdelay", "0", "-muxpreload", "0", "-f", "mpegts", "pipe:1")

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr strings.Builder
	cmd.Stdout, cmd.Stderr = w, &stderr
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
