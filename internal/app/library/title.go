package library

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	episodeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:s(\d{1,2})[ ._-]*e(\d{1,3})|(\d{1,2})x(\d{2,3}))(?:[^0-9]|$)`)
	simpleRe  = regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:e|ep|episode|серия|выпуск)[ ._-]*(\d{1,3})(?:[^0-9]|$)|(?:^|[^0-9])(\d{1,3})[ ._-]*(?:серия|выпуск)`)
	seasonRe  = regexp.MustCompile(`(?i)^s(\d{1,2})(?:e\d{1,3}.*|-s?\d{1,2})?$`)
	yearRe    = regexp.MustCompile(`^(?:19|20)\d{2}$`)
	// techRe matches release tags: everything from the first one on is not title.
	techRe   = regexp.MustCompile(`(?i)^(?:\d{3,4}[pi]|[48]k|uhd|bd-?rip|bd-?remux|br-?rip|blu-?ray|web|web-?dl|web-?rip|web-?dlrip|hd-?rip|dvd-?rip|dvd\d?|hd-?tv|hdtv-?rip|remux|[xh]\.?26[45]|hevc|avc|hdr\d*|sdr|proper|repack|unrated|extended|imax)(?:[-+,].*)?$`)
	digitsRe = regexp.MustCompile(`\d+`)
)

var videoTypes = map[string]string{
	".mkv":  "video/x-matroska",
	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".mov":  "video/quicktime",
	".avi":  "video/x-msvideo",
	".ts":   "video/mp2t",
	".m2ts": "video/mp2t",
	".webm": "video/webm",
	".wmv":  "video/x-ms-wmv",
	".mpg":  "video/mpeg",
}

func isVideo(name string) bool {
	_, ok := videoTypes[strings.ToLower(filepath.Ext(name))]
	return ok
}

// Title makes a release name readable.
func Title(name string) string {
	title, year := cleanTitle(name)
	if year > 0 {
		return fmt.Sprintf("%s (%d)", title, year)
	}
	return title
}

// cleanTitle turns a release name such as "The.Matrix.1999.1080p.BluRay-GRP.mkv"
// into a human title and a release year (0 when unknown).
func cleanTitle(name string) (title string, year int) {
	if isVideo(name) {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	// Dots are separators only in names that do not use spaces ("Mr. Robot").
	if !strings.Contains(name, " ") {
		name = strings.ReplaceAll(name, ".", " ")
	}
	name = strings.ReplaceAll(name, "_", " ")

	// A leading "[Group]" is the release group, not part of the title.
	if strings.HasPrefix(name, "[") {
		if end := strings.Index(name, "]"); end > 0 && end < len(name)-1 {
			name = name[end+1:]
		}
	}

	words := strings.Fields(strings.NewReplacer("(", " ", ")", " ", "[", " ", "]", " ").Replace(name))
	end, season := len(words), 0
	for i, word := range words {
		if m := seasonRe.FindStringSubmatch(word); m != nil && i > 0 {
			season, _ = strconv.Atoi(m[1])
			end = i
			break
		}
		if lower := strings.ToLower(word); i > 0 && (lower == "season" || lower == "сезон") {
			end = i
			if n, err := strconv.Atoi(words[i-1]); err == nil && i > 1 {
				season, end = n, i-1
			} else if i+1 < len(words) {
				season, _ = strconv.Atoi(words[i+1])
			}
			break
		}
		if i > 0 && techRe.MatchString(word) {
			end = i
			break
		}
	}
	// The last year before the tags is the release year, so that numbers inside
	// the title survive: "Blade Runner 2049 (2017)", "1917 (2019)".
	for i := end - 1; i > 0; i-- {
		if y, _ := strconv.Atoi(words[i]); yearRe.MatchString(words[i]) && y <= time.Now().Year()+1 {
			year, end = y, i
			break
		}
	}

	title = strings.TrimFunc(strings.Join(words[:end], " "), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("-–—.,|/", r)
	})
	if title == "" {
		title = strings.TrimSpace(name)
	}
	if season > 0 {
		title = fmt.Sprintf("%s · сезон %d", title, season)
	}
	return title, year
}

// isSeries reports whether the videos of one torrent are episodes of a series
// rather than a pack of unrelated films.
func isSeries(names []string) bool {
	if len(names) < 2 {
		return false
	}
	episodes, shapes := 0, map[string]int{}
	for _, name := range names {
		if episodeRe.MatchString(name) || simpleRe.MatchString(name) {
			episodes++
		}
		shapes[digitsRe.ReplaceAllString(strings.ToLower(name), "#")]++
	}
	if episodes*2 >= len(names) {
		return true
	}
	// "Фильм 01.avi", "Фильм 02.avi": names that differ only in numbers.
	for _, count := range shapes {
		if count*2 > len(names) {
			return true
		}
	}
	return false
}

// episodeLabel names an episode for people; index is its 0-based position.
func episodeLabel(name string, index int) string {
	if m := episodeRe.FindStringSubmatch(name); m != nil {
		season, episode := m[1], m[2]
		if season == "" {
			season, episode = m[3], m[4]
		}
		s, _ := strconv.Atoi(season)
		e, _ := strconv.Atoi(episode)
		return fmt.Sprintf("Сезон %d, серия %d", s, e)
	}
	if m := simpleRe.FindStringSubmatch(name); m != nil {
		e, _ := strconv.Atoi(m[1] + m[2])
		return fmt.Sprintf("Серия %d", e)
	}
	return fmt.Sprintf("Серия %d", index+1)
}

// naturalLess orders names the way people do: "Серия 2" before "Серия 10".
func naturalLess(a, b string) bool {
	x, y := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		if isDigit(x[i]) && isDigit(y[j]) {
			si, sj := i, j
			for i < len(x) && isDigit(x[i]) {
				i++
			}
			for j < len(y) && isDigit(y[j]) {
				j++
			}
			m := strings.TrimLeft(string(x[si:i]), "0")
			n := strings.TrimLeft(string(y[sj:j]), "0")
			if len(m) != len(n) {
				return len(m) < len(n)
			}
			if m != n {
				return m < n
			}
			continue
		}
		if x[i] != y[j] {
			return x[i] < y[j]
		}
		i++
		j++
	}
	return len(x)-i < len(y)-j
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }
