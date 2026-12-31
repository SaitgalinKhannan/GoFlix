package library

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hlsPiece    = 2   // seconds in one converted piece
	hlsAhead    = 4   // pieces worth waiting for; further away it is faster to restart
	hlsKeep     = 300 // seconds already watched left on disk, for short steps back
	hlsKeepCopy = 60  // the same without conversion, where pieces are many times bigger
	hlsPatience = 40 * time.Second
	hlsIdle     = 10 * time.Minute // long enough for a pause
	hlsMaxLive  = 3
)

// QualityOriginal sends the picture as it is in the file, only repacked.
const QualityOriginal = "original"

// hlsSize is what a picture is converted to.
type hlsSize struct {
	width                  int
	rate, maxRate, bufSize string
}

var hlsSizes = map[string]hlsSize{
	"720":  {1280, "3M", "4M", "8M"},
	"1080": {1920, "6M", "8M", "16M"},
}

// HLSOptions select what a viewer gets.
type HLSOptions struct {
	Audio   int
	Quality string  // a key of hlsSizes or QualityOriginal
	At      float64 // where the viewing starts, seconds
}

// HLS converts films for phones and browsers, which cannot play most release
// files. The playlist covers the whole film from the start; pieces are made when
// the player asks for them, so it can jump anywhere.
type HLS struct {
	dir     string
	tonemap bool
	gpu     func() string // the graphics card to convert with, "" if none works

	mu       sync.Mutex
	sessions map[string]*hlsSession
}

type hlsSession struct {
	file    *File
	audio   int
	size    hlsSize
	copied  bool      // the picture is not converted
	starts  []float64 // where every piece begins
	first   int       // the piece the viewing starts from
	dir     string
	tonemap bool
	gpu     string    // used by one conversion at a time
	usedAt  time.Time // guarded by HLS.mu

	mu     sync.Mutex // guards the fields below
	header []byte     // of copied pieces, once it is known
	from   int        // first piece of the running conversion
	next   int        // first piece it has not made yet
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	closed bool
}

// NewHLS prepares a converter that keeps its files in a subfolder of tempDir.
func NewHLS(tempDir string) (*HLS, error) {
	dir := filepath.Join(tempDir, "goflix-hls")
	// Leftovers of a previous run are useless: their sessions are gone.
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	filters, _ := exec.Command("ffmpeg", "-v", "error", "-filters").Output()
	return &HLS{
		dir:      dir,
		tonemap:  strings.Contains(string(filters), " zscale "),
		gpu:      sync.OnceValue(findGPU),
		sessions: map[string]*hlsSession{},
	}, nil
}

// findGPU returns a graphics card that can encode video. A small processor
// cannot convert 4K as fast as it is watched, while its built-in graphics can.
func findGPU() string {
	devices, _ := filepath.Glob("/dev/dri/renderD*")
	for _, device := range devices {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-nostdin", "-vaapi_device", device,
			"-f", "lavfi", "-i", "testsrc2=s=1280x720:d=0.2", "-vf", "format=nv12,hwupload,scale_vaapi=w=640:h=-2",
			"-c:v", "h264_vaapi", "-f", "null", "-").Run()
		cancel()
		if err == nil {
			log.Printf("[hls] converting video with %s", device)
			return device
		}
	}
	log.Print("[hls] converting video with the processor")
	return ""
}

// Open creates a session for one viewing.
func (h *HLS) Open(ctx context.Context, f *File, opt HLSOptions) (string, error) {
	if f.Media == nil || f.Media.Duration <= 0 {
		return "", errors.New("the length of the film is unknown")
	}
	s := &hlsSession{file: f, audio: opt.Audio, tonemap: h.tonemap, usedAt: time.Now()}
	if opt.Quality == QualityOriginal && f.Media.copyable() {
		var err error
		if s.starts, err = keyframes(ctx, f); err != nil {
			return "", err
		}
		s.copied = true
		s.starts[0] = 0
	} else {
		s.gpu = h.gpu()
		size, ok := hlsSizes[opt.Quality]
		if !ok {
			size = hlsSizes["720"]
		}
		s.size = size
		// A tail of a few frames may not become a piece at all.
		for i := range max(1, int(math.Ceil(f.Media.Duration/hlsPiece-0.1))) {
			s.starts = append(s.starts, float64(i*hlsPiece))
		}
	}
	for s.first+1 < len(s.starts) && s.starts[s.first+1] <= opt.At {
		s.first++
	}
	id := rand.Text()
	s.dir = filepath.Join(h.dir, id)
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for len(h.sessions) >= hlsMaxLive {
		var oldest string
		for id, s := range h.sessions {
			if oldest == "" || s.usedAt.Before(h.sessions[oldest].usedAt) {
				oldest = id
			}
		}
		go h.sessions[oldest].close()
		delete(h.sessions, oldest)
	}
	h.sessions[id] = s
	return id, nil
}

func (h *HLS) session(id string) (*hlsSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[id]
	if s == nil {
		return nil, ErrNotFound
	}
	s.usedAt = time.Now()
	return s, nil
}

// Playlist lists the pieces of the whole film.
func (h *HLS) Playlist(id string) (string, error) {
	s, err := h.session(id)
	if err != nil {
		return "", err
	}
	longest := 0.0
	for i := range s.starts {
		longest = max(longest, s.length(i))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-INDEPENDENT-SEGMENTS\n",
		int(math.Ceil(longest)))
	if s.copied {
		b.WriteString("#EXT-X-MAP:URI=\"init.mp4\"\n")
	}
	for i := range s.starts {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\n%d%s\n", s.length(i), i, s.extension())
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String(), nil
}

func (s *hlsSession) length(n int) float64 {
	if n+1 < len(s.starts) {
		return s.starts[n+1] - s.starts[n]
	}
	return max(0.1, s.file.Media.Duration-s.starts[n])
}

// extension tells the container: phones take HEVC only in MP4.
func (s *hlsSession) extension() string {
	if s.copied {
		return ".m4s"
	}
	return ".ts"
}

func (s *hlsSession) piece(n int) string {
	return filepath.Join(s.dir, strconv.Itoa(n)+s.extension())
}

// Init returns the header that all copied pieces share.
func (h *HLS) Init(ctx context.Context, id string) ([]byte, error) {
	s, err := h.session(id)
	if err != nil {
		return nil, err
	}
	if !s.copied {
		return nil, ErrNotFound
	}
	deadline := time.After(hlsPatience)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if header, err := s.loadHeader(); header != nil || err != nil {
			return header, err
		}
		select {
		case <-tick.C:
		case <-deadline:
			return nil, errors.New("conversion is too slow")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// loadHeader returns nil while the header is not ready. It does not wait for a
// certain conversion: players ask for the header and for a piece at once, and
// the piece may start another conversion.
func (s *hlsSession) loadHeader() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.header != nil {
		return s.header, nil
	}
	if s.done == nil {
		_, err := s.start(s.first)
		return nil, err
	}
	select {
	case <-s.done:
		if s.err != nil {
			return nil, s.err
		}
	default:
	}
	// It is finished only together with the first piece.
	if !exists(s.piece(s.from)) {
		return nil, nil
	}
	header, err := os.ReadFile(filepath.Join(s.dir, "init.mp4"))
	s.header = header
	return header, err
}

// Piece returns the path of a piece, converting the film from that place when
// it is not ready and not about to be.
func (h *HLS) Piece(ctx context.Context, id string, n int) (string, error) {
	s, err := h.session(id)
	if err != nil {
		return "", err
	}
	if n < 0 || n >= len(s.starts) {
		return "", ErrNotFound
	}
	keep, average := float64(hlsKeep), s.file.Media.Duration/float64(len(s.starts))
	if s.copied {
		keep = hlsKeepCopy
	}
	_ = os.Remove(s.piece(n - int(math.Ceil(keep/average))))
	return s.piece(n), s.wait(ctx, n)
}

// wait returns when piece n is ready.
func (s *hlsSession) wait(ctx context.Context, n int) error {
	path := s.piece(n)
	if exists(path) {
		return nil
	}
	done, err := s.require(n)
	if err != nil {
		return err
	}

	deadline := time.After(hlsPatience)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if exists(path) {
				return nil
			}
		case <-done:
			if exists(path) {
				return nil
			}
			return ErrNotFound
		case <-deadline:
			return errors.New("conversion is too slow")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// require makes sure a conversion that will reach piece n is running and
// returns a channel that is closed when it ends.
func (s *hlsSession) require(n int) (<-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done != nil && !s.closed {
		for exists(s.piece(s.next)) {
			s.next++
		}
		if exists(s.piece(n)) || n >= s.next && n <= s.next+hlsAhead {
			select {
			case <-s.done:
				if s.err != nil {
					return nil, s.err
				}
			default:
			}
			return s.done, nil
		}
		s.cancel()
		<-s.done
		// Start clean, so that finished pieces are always one unbroken run.
		if err := os.RemoveAll(s.dir); err != nil {
			return nil, err
		}
		if err := os.Mkdir(s.dir, 0o700); err != nil {
			return nil, err
		}
	}
	return s.start(n)
}

// start begins a conversion at piece n. The caller holds the lock and has ended
// the previous one.
func (s *hlsSession) start(n int) (<-chan struct{}, error) {
	if s.closed {
		return nil, ErrNotFound
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.from, s.next, s.cancel, s.done, s.err = n, n, cancel, done, nil
	go func() {
		defer close(done)
		if err := s.convert(ctx, n); err != nil && ctx.Err() == nil {
			log.Printf("[hls] %s: %v", s.file.Rel, err)
			s.err = err // read only after done is closed
		}
	}()
	return done, nil
}

func (s *hlsSession) convert(ctx context.Context, from int) error {
	if s.copied {
		return s.repack(ctx, from)
	}
	if s.gpu != "" {
		err := s.encode(ctx, from, s.hardware())
		if err == nil || ctx.Err() != nil || exists(s.piece(from)) {
			return err
		}
		log.Printf("[hls] %s: the graphics card cannot convert it, trying the processor: %v", s.file.Rel, err)
		s.gpu = ""
	}
	return s.encode(ctx, from, s.software())
}

// videoOptions are the parts of an ffmpeg command that depend on what converts
// the picture.
type videoOptions struct {
	input  []string
	output []string
}

func (s *hlsSession) software() videoOptions {
	filter := fmt.Sprintf("scale='min(%d,iw)':-2", s.size.width)
	if s.file.Media.HDR && s.tonemap {
		filter += ",zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709," +
			"tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv"
	}
	return videoOptions{output: []string{"-vf", filter + ",format=yuv420p", "-c:v", "libx264", "-preset", "veryfast",
		"-crf", "23", "-maxrate", s.size.maxRate, "-bufsize", s.size.bufSize, "-sc_threshold", "0"}}
}

func (s *hlsSession) hardware() videoOptions {
	// Frames that the card cannot decode come from the processor and are uploaded.
	filter := fmt.Sprintf("format=nv12|p010|vaapi,hwupload,scale_vaapi=w='min(%d,iw)':h=-2", s.size.width)
	if s.file.Media.HDR {
		filter += ":format=p010,tonemap_vaapi=format=nv12:t=bt709:m=bt709:p=bt709"
	} else {
		filter += ":format=nv12"
	}
	return videoOptions{
		input: []string{"-init_hw_device", "vaapi=gpu:" + s.gpu, "-filter_hw_device", "gpu",
			"-hwaccel", "vaapi", "-hwaccel_device", "gpu", "-hwaccel_output_format", "vaapi"},
		output: []string{"-vf", filter, "-c:v", "h264_vaapi",
			"-b:v", s.size.rate, "-maxrate", s.size.maxRate, "-bufsize", s.size.bufSize},
	}
}

// encode converts the film from a piece on.
func (s *hlsSession) encode(ctx context.Context, from int, video videoOptions) error {
	start := seconds(s.starts[from])
	args := []string{"-readrate", "1.5", "-readrate_initial_burst", "60"}
	args = append(args, video.input...)
	args = append(args, "-ss", start, "-i", s.file.Path)
	args = append(args, s.streams()...)
	args = append(args, video.output...)
	args = append(args,
		"-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", hlsPiece),
		"-output_ts_offset", start, "-muxdelay", "0", "-muxpreload", "0",
		"-f", "hls", "-hls_time", strconv.Itoa(hlsPiece))
	return s.ffmpeg(ctx, from, args)
}

// repack copies the picture from a piece on and converts only the sound.
func (s *hlsSession) repack(ctx context.Context, from int) error {
	start := s.starts[from]
	// Films are big here, so stay just a little ahead of the viewer.
	args := []string{"-readrate", "1.02", "-readrate_initial_burst", "40"}
	if from > 0 {
		// A little later than the keyframe, to land on it and not on the previous one.
		args = append(args, "-ss", seconds(start+min(0.2, s.length(from)/2)), "-noaccurate_seek")
	}
	args = append(args, "-i", s.file.Path)
	args = append(args, s.streams()...)
	args = append(args, "-c:v", "copy")
	if s.file.Media.Video == "hevc" {
		args = append(args, "-tag:v", "hvc1") // the only name Apple devices know it by
	}
	args = append(args, "-copyts", "-start_at_zero", "-avoid_negative_ts", "disabled",
		"-f", "hls", "-hls_time", "0.01", // a piece per keyframe
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_options", "movflags=+frag_discont")
	return s.ffmpeg(ctx, from, args)
}

// streams selects the picture and the sound, which is always converted.
func (s *hlsSession) streams() []string {
	return []string{"-map", "0:v:0", "-map", fmt.Sprintf("0:a:%d?", s.audio),
		"-c:a", "aac", "-ac", "2", "-ar", "48000", "-b:a", "160k"}
}

// ffmpeg makes numbered pieces until the end of the film.
func (s *hlsSession) ffmpeg(ctx context.Context, from int, args []string) error {
	args = append([]string{"-v", "error", "-nostdin"}, args...)
	args = append(args, "-hls_list_size", "1", "-hls_flags", "temp_file", "-start_number", strconv.Itoa(from),
		"-hls_segment_filename", filepath.Join(s.dir, "%d"+s.extension()), filepath.Join(s.dir, "ffmpeg.m3u8"))
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func seconds(at float64) string {
	return strconv.FormatFloat(at, 'f', 3, 64)
}

func (s *hlsSession) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.done != nil {
		s.cancel()
		<-s.done
	}
	if err := os.RemoveAll(s.dir); err != nil {
		log.Printf("[hls] cleanup: %v", err)
	}
}

// Close ends a session and deletes its files.
func (h *HLS) Close(id string) {
	h.mu.Lock()
	s := h.sessions[id]
	delete(h.sessions, id)
	h.mu.Unlock()
	if s != nil {
		s.close()
	}
}

// Run removes abandoned sessions until ctx is done, then removes all of them.
func (h *HLS) Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		var idle []string
		h.mu.Lock()
		for id, s := range h.sessions {
			if ctx.Err() != nil || time.Since(s.usedAt) > hlsIdle {
				idle = append(idle, id)
			}
		}
		h.mu.Unlock()
		for _, id := range idle {
			h.Close(id)
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
