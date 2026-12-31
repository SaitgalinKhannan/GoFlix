package library

import (
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"time"
)

// Channel is a channel as players and pages see it: what to play and from where.
type Channel struct {
	ID       string  `json:"id"`
	Number   int     `json:"number"`
	Color    int     `json:"color"` // 0..5, the same on every screen
	Title    string  `json:"title"`
	Year     int     `json:"year,omitempty"`
	Episode  string  `json:"episode,omitempty"`
	Quality  string  `json:"quality,omitempty"`
	File     string  `json:"file"`
	Position float64 `json:"position"` // seconds
	Duration float64 `json:"duration"` // seconds, 0 when unknown
	Audio    int     `json:"audio"`    // audio track number
	TVAudio  int     `json:"tvAudio"`  // the same among the tracks the TV knows
	// Convert is set when the TV cannot decode the sound (or, with
	// ConvertVideo, the picture) and needs the converted stream.
	Convert      bool `json:"convert"`
	ConvertVideo bool `json:"convertVideo"`
	OnAir        bool `json:"onAir"`
	Last         bool `json:"last"` // the channel that was watched last
	// Original is set when browsers may get the picture as it is in the file.
	Original *Original `json:"original,omitempty"`
	Width    int       `json:"width,omitempty"` // of the picture
}

// Original tells what watching without conversion takes.
type Original struct {
	Type string `json:"type"` // for HTMLMediaElement.canPlayType
	Rate int    `json:"rate"` // average, Mbit/s
}

// Progress is the watched share, 0..100.
func (c Channel) Progress() float64 {
	if c.Duration <= 0 {
		return 0
	}
	return math.Min(100, c.Position/c.Duration*100)
}

// Channels lists all channels ordered by number.
func (l *Library) Channels() []Channel {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]Channel, 0, len(l.channels))
	for _, ch := range l.channels {
		out = append(out, l.view(ch))
	}
	return out
}

// Channel returns one channel.
func (l *Library) Channel(id string) (Channel, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if ch := l.find(id); ch != nil {
		return l.view(ch), nil
	}
	return Channel{}, ErrNotFound
}

func (l *Library) view(ch *channel) Channel {
	saved := l.state.Channels[ch.key]
	index, position := resume(ch, saved)
	file := ch.files[index]
	v := Channel{
		ID: ch.id, Number: saved.Number, Color: (saved.Number - 1) % 6,
		Title: ch.title, Year: ch.year,
		File: file.ID, Position: position,
		OnAir: time.Since(saved.SeenAt) < onAirFor,
		Last:  l.state.Last == ch.key,
	}
	if saved.Title != "" {
		v.Title = saved.Title
	}
	if ch.series {
		v.Episode = episodeLabel(filepath.Base(file.Rel), index)
	}
	if m := file.Media; m != nil {
		v.Duration, v.Quality = m.Duration, m.Quality()
		v.Audio = l.audioOf(saved, m)
		v.TVAudio = m.tvTrack(v.Audio)
		v.Width = m.Width
		if m.copyable() && m.Duration > 0 {
			v.Original = &Original{Type: m.browserType(), Rate: int(math.Ceil(m.rate))}
		}
		v.ConvertVideo = !m.videoOK
		v.Convert = v.ConvertVideo || (v.Audio < len(m.Audio) && !m.Audio[v.Audio].Playable)
	}
	return v
}

func (l *Library) audioOf(saved *savedChannel, m *Media) int {
	if saved.Audio != nil && *saved.Audio < len(m.Audio) {
		return *saved.Audio
	}
	return m.pickAudio(l.language)
}

// resume decides which episode to play and from which second. An episode left
// during the credits is over: the next one starts, a film starts again.
func resume(ch *channel, saved *savedChannel) (index int, position float64) {
	for i, f := range ch.files {
		if f.Rel == saved.File {
			index, position = i, saved.Position
			break
		}
	}
	if m := ch.files[index].Media; m != nil && m.Duration > 0 && position >= m.Duration*watchedShare {
		return (index + 1) % len(ch.files), 0
	}
	return index, position
}

// Report records what a player is showing.
type Report struct {
	Channel  string  `json:"channel"`
	File     string  `json:"file"`
	Position float64 `json:"position"`
	Finished bool    `json:"finished"` // the file played to its end
	Stopped  bool    `json:"stopped"`  // the viewer left the channel
}

// Report saves the position and returns the channel as it should continue: after
// a finished episode that is the next one.
func (l *Library) Report(r Report) (Channel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := l.find(r.Channel)
	if ch == nil {
		return Channel{}, ErrNotFound
	}
	index := -1
	for i, f := range ch.files {
		if f.ID == r.File {
			index = i
		}
	}
	if index < 0 || r.Position < 0 || math.IsNaN(r.Position) || math.IsInf(r.Position, 0) {
		return Channel{}, fmt.Errorf("%w: file %q", ErrNotFound, r.File)
	}
	saved := l.state.Channels[ch.key]
	if r.Finished {
		index = (index + 1) % len(ch.files)
		r.Position = 0
	}
	saved.File, saved.Position = ch.files[index].Rel, r.Position
	saved.SeenAt = time.Now()
	if r.Stopped {
		saved.SeenAt = time.Time{}
	}
	l.state.Last = ch.key
	return l.view(ch), l.save()
}

// Episode and AudioChoice are what a channel can be switched to.
type (
	Episode struct {
		File    string `json:"file"`
		Label   string `json:"label"`
		Current bool   `json:"current"`
	}
	AudioChoice struct {
		Index   int    `json:"index"`
		Label   string `json:"label"`
		Current bool   `json:"current"`
	}
)

// Options lists the episodes and audio tracks a channel can be switched to.
func (l *Library) Options(id string) (episodes []Episode, audio []AudioChoice, err error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	ch := l.find(id)
	if ch == nil {
		return nil, nil, ErrNotFound
	}
	saved := l.state.Channels[ch.key]
	current, _ := resume(ch, saved)
	if ch.series {
		for i, f := range ch.files {
			episodes = append(episodes, Episode{File: f.ID, Label: episodeLabel(filepath.Base(f.Rel), i), Current: i == current})
		}
	}
	if m := ch.files[current].Media; m != nil {
		chosen := l.audioOf(saved, m)
		for i, track := range m.Audio {
			audio = append(audio, AudioChoice{Index: i, Label: track.label(i), Current: i == chosen})
		}
	}
	return episodes, audio, nil
}

var languages = map[string]string{
	"rus": "Русский", "eng": "Английский", "jpn": "Японский", "ukr": "Украинский",
	"kaz": "Казахский", "tat": "Татарский", "bak": "Башкирский", "tur": "Турецкий",
	"fre": "Французский", "fra": "Французский", "ger": "Немецкий", "deu": "Немецкий",
	"spa": "Испанский", "ita": "Итальянский", "kor": "Корейский", "chi": "Китайский", "zho": "Китайский",
}

func (t AudioTrack) label(index int) string {
	label := languages[t.Language]
	if label == "" {
		label = fmt.Sprintf("Дорожка %d", index+1)
	}
	if t.Title != "" {
		label += ", " + t.Title
	}
	return fmt.Sprintf("%s (%s)", label, t.Codec)
}

// Settings are the user's changes to a channel.
type Settings struct {
	Title   string // empty restores the automatic title
	File    string // switch to this episode, empty keeps the current one
	Audio   int    // audio track, -1 keeps the automatic choice
	Restart bool   // forget the position
}

// Configure applies settings to a channel.
func (l *Library) Configure(id string, s Settings) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := l.find(id)
	if ch == nil {
		return ErrNotFound
	}
	saved := l.state.Channels[ch.key]
	index, position := resume(ch, saved)
	for i, f := range ch.files {
		if f.ID == s.File && i != index {
			index, position = i, 0
		}
	}
	if s.Restart {
		position = 0
	}
	saved.File, saved.Position = ch.files[index].Rel, position
	if saved.Title = s.Title; s.Title == ch.title {
		saved.Title = ""
	}
	if m := ch.files[index].Media; s.Audio >= 0 && m != nil && s.Audio < len(m.Audio) && s.Audio != l.audioOf(saved, m) {
		saved.Audio = &s.Audio
	}
	return l.save()
}

func hasTool(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
