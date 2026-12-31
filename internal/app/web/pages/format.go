package pages

import (
	"GoFlix/internal/app/library"
	"GoFlix/internal/app/torrent"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// number prints one decimal with a comma, dropping it when it says nothing.
func number(v float64) string {
	if v >= 100 || v == math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', 1, 64), ".", ",", 1)
}

func formatBytes(n int64) string {
	units := []string{"Б", "КБ", "МБ", "ГБ", "ТБ"}
	v, i := float64(max(n, 0)), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return number(v) + " " + units[i]
}

func formatSpeed(n int64) string { return formatBytes(n) + "/с" }

func formatClock(seconds float64) string {
	s := int(seconds)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// formatSpan prints a duration the way people say it: "1 ч 12 мин". Its spaces
// are non-breaking, so a number never parts from its unit.
func formatSpan(seconds float64) string {
	minutes := int(math.Ceil(seconds / 60))
	switch days := minutes / 1440; {
	case days > 0:
		return fmt.Sprintf("%d дн. %d ч", days, minutes/60%24)
	case minutes >= 60 && minutes%60 == 0:
		return fmt.Sprintf("%d ч", minutes/60)
	case minutes >= 60:
		return fmt.Sprintf("%d ч %d мин", minutes/60, minutes%60)
	default:
		return fmt.Sprintf("%d мин", minutes)
	}
}

// formatMiB prints a limit for an input field, empty when unlimited.
func formatMiB(bytes int64) string {
	if bytes <= 0 {
		return ""
	}
	return strings.Replace(strconv.FormatFloat(math.Round(float64(bytes)/(1<<20)*100)/100, 'f', -1, 64), ".", ",", 1)
}

// parseMiB reads a limit typed by a person: "1,5", "2" or nothing.
func parseMiB(s string) (int64, error) {
	s = strings.Replace(strings.TrimSpace(s), ",", ".", 1)
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v >= 0 && v <= 1<<20) {
		return 0, fmt.Errorf("не понимаю скорость «%s»", s)
	}
	return int64(math.Round(v * (1 << 20))), nil
}

func formatPercent(share float64) string {
	return strconv.FormatFloat(math.Max(0, math.Min(1, share))*100, 'f', 1, 64)
}

// channelMeta is the line under a channel title.
func channelMeta(c library.Channel) string {
	var parts []string
	if c.Episode != "" {
		parts = append(parts, c.Episode)
	} else if c.Year > 0 {
		parts = append(parts, strconv.Itoa(c.Year))
	}
	if c.Quality != "" {
		parts = append(parts, c.Quality)
	}
	switch {
	case c.Duration > 0 && c.Position > 0:
		parts = append(parts, "осталось "+formatSpan(c.Duration-c.Position))
	case c.Duration > 0:
		parts = append(parts, formatSpan(c.Duration))
	}
	return strings.Join(parts, " · ")
}

var statusNames = map[torrent.Status]string{
	torrent.StatusMetadata:    "Узнаю, что внутри",
	torrent.StatusChecking:    "Проверяю файлы",
	torrent.StatusQueued:      "В очереди",
	torrent.StatusDownloading: "Скачивается",
	torrent.StatusSeeding:     "Готово, раздаётся",
	torrent.StatusCompleted:   "Готово",
	torrent.StatusPaused:      "На паузе",
	torrent.StatusError:       "Ошибка",
}

func torrentDetails(t torrent.TorrentStatus) string {
	var parts []string
	if t.Progress < 1 {
		parts = append(parts, formatBytes(t.Downloaded)+" из "+formatBytes(t.Size))
	} else {
		parts = append(parts, formatBytes(t.Size))
	}
	if t.DownloadSpeed > 0 {
		parts = append(parts, "↓ "+formatSpeed(t.DownloadSpeed))
	}
	if t.UploadSpeed > 0 {
		parts = append(parts, "↑ "+formatSpeed(t.UploadSpeed))
	}
	if t.Eta > 0 {
		parts = append(parts, "ещё "+formatSpan(float64(t.Eta)))
	}
	if t.Status == torrent.StatusDownloading {
		parts = append(parts, fmt.Sprintf("раздают: %d", t.Seeders))
	}
	return strings.Join(parts, " · ")
}

func isActive(t torrent.TorrentStatus) bool {
	switch t.Status {
	case torrent.StatusDownloading, torrent.StatusSeeding, torrent.StatusMetadata, torrent.StatusChecking:
		return true
	}
	return false
}

type speeds struct{ Down, Up int64 }

func totalSpeed(list []torrent.TorrentStatus) (s speeds) {
	for _, t := range list {
		s.Down += t.DownloadSpeed
		s.Up += t.UploadSpeed
	}
	return s
}
