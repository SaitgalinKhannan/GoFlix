// Package library turns the folder with downloaded films into TV channels.
// A film is one channel, a series is one channel that plays its episodes in
// order, and every channel remembers where it was left.
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	rescanEvery = 30 * time.Second
	// A film left during the credits counts as watched.
	watchedShare = 0.95
	// A channel is "on air" while its player keeps reporting.
	onAirFor = 30 * time.Second
)

// ErrNotFound is returned for unknown channels and files.
var ErrNotFound = errors.New("not found")

// File is one video on disk.
type File struct {
	ID    string
	Path  string // absolute
	Rel   string // relative to the library root
	Media *Media // nil until probed or when ffprobe failed
	size  int64
	mtime time.Time
}

// ContentType returns the MIME type players expect for the file.
func (f *File) ContentType() string {
	return videoTypes[strings.ToLower(filepath.Ext(f.Path))]
}

type channel struct {
	id     string
	key    string // stable name in the state file
	title  string // derived from the release name
	year   int
	series bool
	files  []*File
}

// savedChannel is what survives a restart.
type savedChannel struct {
	Number   int       `json:"number"`
	Title    string    `json:"title,omitempty"` // set by the user
	File     string    `json:"file,omitempty"`  // current episode
	Position float64   `json:"position,omitempty"`
	Audio    *int      `json:"audio,omitempty"` // chosen audio track
	SeenAt   time.Time `json:"seenAt,omitzero"`
}

type savedState struct {
	Last     string                   `json:"last,omitempty"`
	Channels map[string]*savedChannel `json:"channels"`
}

// Library watches the media folder and keeps the channel list.
type Library struct {
	root      string
	stateFile string
	language  string // preferred audio language, ISO 639-2
	canProbe  bool

	scanMu sync.Mutex // one scan at a time

	mu       sync.RWMutex
	channels []*channel // sorted by number
	files    map[string]*File
	state    savedState
}

// New loads saved positions. Call Run to start watching the folder.
func New(root, stateFile, language string) (*Library, error) {
	l := &Library{
		root:      root,
		stateFile: stateFile,
		language:  language,
		canProbe:  hasTool("ffprobe"),
		files:     map[string]*File{},
		state:     savedState{Channels: map[string]*savedChannel{}},
	}
	if !l.canProbe {
		log.Println("[library] ffprobe not found: durations and sound conversion are unavailable")
	}
	data, err := os.ReadFile(stateFile)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &l.state); err != nil {
		return nil, err
	}
	if l.state.Channels == nil {
		l.state.Channels = map[string]*savedChannel{}
	}
	return l, nil
}

// Run rescans the folder until ctx is done.
func (l *Library) Run(ctx context.Context) {
	ticker := time.NewTicker(rescanEvery)
	defer ticker.Stop()
	for {
		if err := l.Scan(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[library] scan: %v", err)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// Scan rebuilds the channel list from disk. Unfinished downloads carry the
// ".part" suffix and are therefore invisible here.
func (l *Library) Scan(ctx context.Context) error {
	l.scanMu.Lock()
	defer l.scanMu.Unlock()

	groups := map[string][]*File{} // top-level entry → videos
	err := filepath.WalkDir(l.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == l.root {
				return err
			}
			log.Printf("[library] skip %s: %v", path, err)
			return nil
		}
		if d.IsDir() || !isVideo(d.Name()) || strings.Contains(strings.ToLower(d.Name()), "sample") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil // deleted while scanning
		}
		rel, err := filepath.Rel(l.root, path)
		if err != nil {
			return err
		}
		top, _, _ := strings.Cut(rel, string(filepath.Separator))
		groups[top] = append(groups[top], &File{
			ID: hashID(rel), Path: path, Rel: rel, size: info.Size(), mtime: info.ModTime(),
		})
		return nil
	})
	if err != nil {
		return err
	}

	l.mu.RLock()
	known := l.files
	l.mu.RUnlock()

	files := map[string]*File{}
	var channels []*channel
	for top, group := range groups {
		for _, f := range group {
			if old := known[f.ID]; old != nil && old.Media != nil && old.size == f.size && old.mtime.Equal(f.mtime) {
				f.Media = old.Media
			} else if l.canProbe {
				media, err := probe(ctx, f.Path)
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					log.Printf("[library] %s: %v", f.Rel, err)
				}
				f.Media = media
			}
			files[f.ID] = f
		}
		channels = append(channels, group2channels(top, group)...)
	}
	sort.Slice(channels, func(i, j int) bool { return naturalLess(channels[i].title, channels[j].title) })

	l.mu.Lock()
	defer l.mu.Unlock()
	changed := l.assignNumbers(channels)
	sort.Slice(channels, func(i, j int) bool {
		return l.state.Channels[channels[i].key].Number < l.state.Channels[channels[j].key].Number
	})
	l.channels, l.files = channels, files
	if changed {
		return l.save()
	}
	return nil
}

func group2channels(top string, files []*File) []*channel {
	sort.Slice(files, func(i, j int) bool { return naturalLess(files[i].Rel, files[j].Rel) })
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = filepath.Base(f.Rel)
	}
	if len(files) == 1 || isSeries(names) {
		title, year := cleanTitle(top)
		return []*channel{{id: hashID(top), key: top, title: title, year: year, series: len(files) > 1, files: files}}
	}
	out := make([]*channel, len(files))
	for i, f := range files {
		title, year := cleanTitle(names[i])
		out[i] = &channel{id: f.ID, key: f.Rel, title: title, year: year, files: []*File{f}}
	}
	return out
}

// assignNumbers gives new channels the lowest free numbers. Known channels keep
// theirs, so people can remember them. Must be called with l.mu held.
func (l *Library) assignNumbers(channels []*channel) (changed bool) {
	taken := map[int]bool{}
	var homeless []*channel
	for _, ch := range channels {
		if saved := l.state.Channels[ch.key]; saved != nil && saved.Number > 0 && !taken[saved.Number] {
			taken[saved.Number] = true
		} else {
			homeless = append(homeless, ch)
		}
	}
	next := 1
	for _, ch := range homeless {
		for taken[next] {
			next++
		}
		taken[next] = true
		if l.state.Channels[ch.key] == nil {
			l.state.Channels[ch.key] = &savedChannel{}
		}
		l.state.Channels[ch.key].Number = next
	}
	return len(homeless) > 0
}

// save writes the state atomically. Must be called with l.mu held.
func (l *Library) save() error {
	data, err := json.MarshalIndent(l.state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.stateFile), 0o700); err != nil {
		return err
	}
	tmp := l.stateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.stateFile)
}

// File returns a video by its id.
func (l *Library) File(id string) (*File, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if f := l.files[id]; f != nil {
		return f, nil
	}
	return nil, ErrNotFound
}

func (l *Library) find(id string) *channel {
	for _, ch := range l.channels {
		if ch.id == id {
			return ch
		}
	}
	return nil
}

func hashID(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
