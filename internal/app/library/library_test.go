package library

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func newLibrary(t *testing.T, root, state string) *Library {
	t.Helper()
	l, err := New(root, state, "rus")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	return l
}

func touch(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func titles(l *Library) map[string]Channel {
	out := map[string]Channel{}
	for _, ch := range l.Channels() {
		out[ch.Title] = ch
	}
	return out
}

func TestScanBuildsChannels(t *testing.T) {
	root := t.TempDir()
	touch(t, root,
		"Brat.1997.mkv",
		"Fargo.S01/Fargo.S01E02.mkv", "Fargo.S01/Fargo.S01E01.mkv", "Fargo.S01/sample.mkv", "Fargo.S01/readme.txt",
		"Pack/Alien.1979.mkv", "Pack/Heat.1995.mkv",
		"Unfinished.2020.mkv.part",
	)
	got := titles(newLibrary(t, root, filepath.Join(t.TempDir(), "s.json")))
	if len(got) != 4 {
		t.Fatalf("want 4 channels, got %+v", got)
	}
	if ch := got["Fargo · сезон 1"]; ch.Episode != "Сезон 1, серия 1" {
		t.Errorf("series must start with its first episode: %+v", ch)
	}
	for _, title := range []string{"Brat", "Alien", "Heat"} {
		if _, ok := got[title]; !ok {
			t.Errorf("no channel %q", title)
		}
	}
}

func TestNumbersAndPositionsSurviveRestart(t *testing.T) {
	root, state := t.TempDir(), filepath.Join(t.TempDir(), "s.json")
	touch(t, root, "Brat.1997.mkv", "Heat.1995.mkv")
	l := newLibrary(t, root, state)
	heat := titles(l)["Heat"]
	if _, err := l.Report(Report{Channel: heat.ID, File: heat.File, Position: 125}); err != nil {
		t.Fatal(err)
	}

	touch(t, root, "Alien.1979.mkv") // sorts first, must not take over a number
	got := titles(newLibrary(t, root, state))
	if ch := got["Heat"]; ch.Number != heat.Number || ch.Position != 125 || !ch.Last {
		t.Errorf("Heat changed after restart: %+v, was %+v", ch, heat)
	}
	if ch := got["Alien"]; ch.Number != 3 {
		t.Errorf("new channel must get the next free number: %+v", ch)
	}
}

func TestReportAdvancesSeries(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "Show/Show.S01E01.mkv", "Show/Show.S01E02.mkv")
	l := newLibrary(t, root, filepath.Join(t.TempDir(), "s.json"))
	ch := l.Channels()[0]

	next, err := l.Report(Report{Channel: ch.ID, File: ch.File, Position: 60, Finished: true})
	if err != nil {
		t.Fatal(err)
	}
	if next.Episode != "Сезон 1, серия 2" || next.Position != 0 {
		t.Fatalf("want the second episode from the start, got %+v", next)
	}
	if again, _ := l.Report(Report{Channel: ch.ID, File: next.File, Finished: true}); again.File != ch.File {
		t.Fatalf("after the last episode the series starts over, got %+v", again)
	}
	if _, err := l.Report(Report{Channel: ch.ID, File: "nope"}); err == nil {
		t.Fatal("unknown file must be rejected")
	}
}

func TestResumeSkipsCredits(t *testing.T) {
	media := &Media{Duration: 1000}
	ch := &channel{files: []*File{{Rel: "1", Media: media}, {Rel: "2", Media: media}}}
	if i, pos := resume(ch, &savedChannel{File: "1", Position: 940}); i != 0 || pos != 940 {
		t.Errorf("got %d, %v before the credits", i, pos)
	}
	if i, pos := resume(ch, &savedChannel{File: "1", Position: 960}); i != 1 || pos != 0 {
		t.Errorf("got %d, %v during the credits", i, pos)
	}
}

func TestConfigure(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "Show/Show.S01E01.mkv", "Show/Show.S01E02.mkv")
	l := newLibrary(t, root, filepath.Join(t.TempDir(), "s.json"))
	id := l.Channels()[0].ID
	episodes, _, err := l.Options(id)
	if err != nil || len(episodes) != 2 {
		t.Fatalf("episodes: %+v, %v", episodes, err)
	}
	if err := l.Configure(id, Settings{Title: "Мультики", File: episodes[1].File, Audio: -1}); err != nil {
		t.Fatal(err)
	}
	if ch, _ := l.Channel(id); ch.Title != "Мультики" || ch.File != episodes[1].File {
		t.Fatalf("settings were not applied: %+v", ch)
	}
	if err := l.Configure(id, Settings{Audio: -1}); err != nil {
		t.Fatal(err)
	}
	if ch, _ := l.Channel(id); ch.Title != "Show" {
		t.Fatalf("empty title must restore the automatic one: %+v", ch)
	}
}

func TestPickAudio(t *testing.T) {
	m := &Media{Audio: []AudioTrack{
		{Codec: "ac3", Language: "eng", Default: true, Playable: true},
		{Codec: "dts", Language: "rus"},
		{Codec: "ac3", Language: "rus", Title: "Commentary", Playable: true},
	}}
	if got := m.pickAudio("rus"); got != 1 {
		t.Errorf("preferred language: got track %d", got)
	}
	if got := m.pickAudio("fra"); got != 0 {
		t.Errorf("default track: got track %d", got)
	}
}

// TestConvertDTS runs the real ffmpeg on a small file with DTS sound.
func TestConvertDTS(t *testing.T) {
	if !hasTool("ffmpeg") || !hasTool("ffprobe") {
		t.Skip("ffmpeg is not installed")
	}
	root := t.TempDir()
	src := filepath.Join(root, "Film.2001.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=320x180:rate=25:duration=12",
		"-f", "lavfi", "-i", "sine=duration=12", "-ac", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "50",
		"-c:a", "dca", "-strict", "-2", "-metadata:s:a:0", "language=rus", src).CombinedOutput()
	if err != nil {
		t.Fatalf("make sample: %v: %s", err, out)
	}
	ch := newLibrary(t, root, filepath.Join(t.TempDir(), "s.json")).Channels()[0]
	if !ch.Convert || ch.ConvertVideo || ch.Duration < 11 {
		t.Fatalf("DTS film must need sound conversion only: %+v", ch)
	}

	start := Keyframe(context.Background(), src, 5)
	if start != 4 {
		t.Fatalf("keyframe before 5s: got %v, want 4", start)
	}
	var ts bytes.Buffer
	if err := Convert(context.Background(), &ts, src, ConvertOptions{Start: start}); err != nil {
		t.Fatal(err)
	}
	result := filepath.Join(root, "out.ts")
	if err := os.WriteFile(result, ts.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	media, err := probe(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	if media.Video != "h264" || len(media.Audio) != 1 || media.Audio[0].Codec != "ac3" || media.Duration < 7 || media.Duration > 9 {
		t.Fatalf("unexpected conversion result: %+v", media)
	}
}

// TestHLS plays pieces out of order, the way a jumping viewer does.
func TestHLS(t *testing.T) {
	if !hasTool("ffmpeg") || !hasTool("ffprobe") {
		t.Skip("ffmpeg is not installed")
	}
	src := filepath.Join(t.TempDir(), "film.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=24000/1001:duration=61",
		"-f", "lavfi", "-i", "sine=duration=61", "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", src).CombinedOutput()
	if err != nil {
		t.Fatalf("make sample: %v: %s", err, out)
	}
	media, err := probe(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	for name, gpu := range map[string]func() string{
		"any card":    findGPU,
		"processor":   func() string { return "" },
		"broken card": func() string { return "/dev/null" }, // the processor takes over
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testHLS(t, &File{Path: src, Rel: "film.mkv", Media: media}, gpu)
		})
	}
}

func testHLS(t *testing.T, film *File, gpu func() string) {
	temp := t.TempDir()
	h, err := NewHLS(temp)
	if err != nil {
		t.Fatal(err)
	}
	h.gpu = gpu
	id, err := h.Open(context.Background(), film, HLSOptions{Quality: "720"})
	if err != nil {
		t.Fatal(err)
	}
	if playlist, err := h.Playlist(id); err != nil || strings.Count(playlist, "#EXTINF") != 31 {
		t.Fatalf("want 31 pieces, got %v\n%s", err, playlist)
	}
	for _, n := range []int{25, 26, 0, 1, 30} {
		path, err := h.Piece(context.Background(), id, n)
		if err != nil {
			t.Fatalf("piece %d: %v", n, err)
		}
		start, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=start_time", "-of", "csv=p=0", path).Output()
		if err != nil {
			t.Fatal(err)
		}
		// Every piece must sit at its own place on the film's timeline.
		line, _, _ := strings.Cut(strings.TrimSpace(string(start)), "\n")
		at, err := strconv.ParseFloat(strings.Trim(line, ","), 64)
		if want := float64(n * hlsPiece); err != nil || at < want-0.05 || at > want+0.15 {
			t.Errorf("piece %d starts at %v (%v), want %v", n, at, err, want)
		}
	}
	if _, err := h.Piece(context.Background(), id, 31); err == nil {
		t.Error("a piece past the end must not exist")
	}
	h.Close(id)
	if left, _ := os.ReadDir(filepath.Join(temp, "goflix-hls")); len(left) != 0 {
		t.Errorf("session left files behind: %v", left)
	}
}

// TestOriginalQuality repacks films without converting the picture and checks
// that every piece holds exactly the part the playlist promises.
func TestOriginalQuality(t *testing.T) {
	if !hasTool("ffmpeg") || !hasTool("ffprobe") {
		t.Skip("ffmpeg is not installed")
	}
	for codec, options := range map[string][]string{
		"h264": {"-c:v", "libx264", "-preset", "fast"},
		"hevc": {"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error:bframes=3"},
	} {
		t.Run(codec, func(t *testing.T) {
			t.Parallel()
			src := filepath.Join(t.TempDir(), "film.mkv")
			args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=24000/1001:duration=40",
				"-f", "lavfi", "-i", "sine=duration=40", "-force_key_frames", "1.3,4,9.7,10.9,19,30.5"}
			args = append(append(args, options...), "-c:a", "dca", "-strict", "-2", src)
			if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				t.Fatalf("make sample: %v: %s", err, out)
			}
			media, err := probe(context.Background(), src)
			if err != nil {
				t.Fatal(err)
			}
			film := &File{Path: src, Rel: "film.mkv", Media: media}
			index, err := keyframes(context.Background(), film)
			if err != nil {
				t.Fatal(err)
			}
			scanned, err := scanKeyframes(context.Background(), src)
			if err != nil || !slices.Equal(index, scanned) || len(index) < 7 {
				t.Fatalf("the index says %v, the film has %v (%v)", index, scanned, err)
			}

			h, err := NewHLS(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			id, err := h.Open(context.Background(), film, HLSOptions{Quality: QualityOriginal, At: index[3] + 0.5})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(id)
			if playlist, _ := h.Playlist(id); strings.Count(playlist, "#EXTINF") != len(index) || !strings.Contains(playlist, "init.mp4") {
				t.Fatalf("unexpected playlist:\n%s", playlist)
			}
			// Browsers ask for the first piece of the film together with the header,
			// wherever the viewing starts.
			go func() { _, _ = h.Piece(context.Background(), id, 0) }()
			header, err := h.Init(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{3, 4, 0, 1, len(index) - 1, 2} {
				path, err := h.Piece(context.Background(), id, n)
				if err != nil {
					t.Fatalf("piece %d: %v", n, err)
				}
				piece, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				// Players keep the header they got first, whatever is made later.
				whole := filepath.Join(t.TempDir(), "piece.mp4")
				if err := os.WriteFile(whole, slices.Concat(header, piece), 0o600); err != nil {
					t.Fatal(err)
				}
				end := media.Duration
				if n+1 < len(index) {
					end = index[n+1]
				}
				video, sound := times(t, whole, "v:0"), times(t, whole, "a:0")
				if from, to := slices.Min(video), slices.Max(video); from < index[n]-0.01 || from > index[n]+0.01 || to < end-0.1 || to >= end {
					t.Errorf("piece %d has the picture of %v..%v, want %v..%v", n, from, to, index[n], end)
				}
				if from, to := slices.Min(sound), slices.Max(sound); from < index[n]-0.6 || from > index[n]+0.1 || to < end-0.6 || to > end+0.1 {
					t.Errorf("piece %d has the sound of %v..%v, want %v..%v", n, from, to, index[n], end)
				}
			}
		})
	}
}

func times(t *testing.T, path, stream string) []float64 {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream,
		"-show_entries", "packet=pts_time", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var all []float64
	for line := range strings.Lines(string(out)) {
		at, err := strconv.ParseFloat(strings.Trim(line, ",\n"), 64)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, at)
	}
	if len(all) == 0 {
		t.Fatalf("no %s in %s", stream, path)
	}
	return all
}

func TestSoundForTV(t *testing.T) {
	media, err := parseProbe([]byte(`{"format":{"duration":"60"},"streams":[
		{"codec_type":"video","codec_name":"hevc"},
		{"codec_type":"audio","codec_name":"ac3","channels":6},
		{"codec_type":"audio","codec_name":"dts","channels":6},
		{"codec_type":"audio","codec_name":"aac","channels":8},
		{"codec_type":"audio","codec_name":"truehd","channels":8},
		{"codec_type":"audio","codec_name":"aac","channels":2}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		playable bool
		place    int
	}{{true, 0}, {false, 1}, {false, 1}, {false, 2}, {true, 2}} {
		if got := media.Audio[i].Playable; got != want.playable {
			t.Errorf("track %d: playable %v", i, got)
		}
		if got := media.tvTrack(i); got != want.place {
			t.Errorf("track %d: place %d on the TV, want %d", i, got, want.place)
		}
	}
}
