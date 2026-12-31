package handlers

import (
	"GoFlix/internal/app/library"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Player serves channels and video to the TV, the desktop app and phones.
type Player struct {
	Library *library.Library
	HLS     *library.HLS
}

// Channels lists the channels.
func (p *Player) Channels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, p.Library.Channels())
}

// Report saves the viewing position and answers with what to play next.
func (p *Player) Report(w http.ResponseWriter, r *http.Request) {
	var report library.Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&report); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid report")
		return
	}
	channel, err := p.Library.Report(report)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channel)
}

// Options lists the episodes and sound tracks of a channel.
func (p *Player) Options(w http.ResponseWriter, r *http.Request) {
	episodes, audio, err := p.Library.Options(chi.URLParam(r, "id"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"episodes": episodes, "audio": audio})
}

// SetOptions switches the episode or the sound track, or starts from the beginning.
func (p *Player) SetOptions(w http.ResponseWriter, r *http.Request) {
	var choice struct {
		File    string `json:"file"`
		Audio   *int   `json:"audio"`
		Restart bool   `json:"restart"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&choice); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid options")
		return
	}
	id := chi.URLParam(r, "id")
	channel, err := p.Library.Channel(id)
	if err == nil {
		settings := library.Settings{Title: channel.Title, File: choice.File, Audio: -1, Restart: choice.Restart}
		if choice.Audio != nil {
			settings.Audio = *choice.Audio
		}
		err = p.Library.Configure(id, settings)
	}
	if err == nil {
		channel, err = p.Library.Channel(id)
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, channel)
}

// File serves a video as is, with seeking.
func (p *Player) File(w http.ResponseWriter, r *http.Request) {
	file, err := p.Library.File(chi.URLParam(r, "file"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	f, err := os.Open(file.Path)
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", file.ContentType())
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// Convert streams a video with sound the TV understands. The stream cannot be
// rewound: to seek, the player asks for a new one with another start.
func (p *Player) Convert(w http.ResponseWriter, r *http.Request) {
	file, err := p.Library.File(chi.URLParam(r, "file"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	query := r.URL.Query()
	audio, _ := strconv.Atoi(query.Get("audio"))
	err = library.Convert(r.Context(), w, file.Path, library.ConvertOptions{
		Audio: max(audio, 0),
		Start: seconds(query.Get("start")),
		Video: query.Get("video") == "1",
	})
	if err != nil {
		log.Printf("[player] convert %s: %v", file.Rel, err)
	}
}

// Keyframe tells where a converted stream would really start.
func (p *Player) Keyframe(w http.ResponseWriter, r *http.Request) {
	file, err := p.Library.File(chi.URLParam(r, "file"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	at := library.Keyframe(r.Context(), file.Path, seconds(r.URL.Query().Get("at")))
	writeJSON(w, http.StatusOK, map[string]float64{"start": at})
}

// OpenHLS prepares a phone-friendly version of a video.
func (p *Player) OpenHLS(w http.ResponseWriter, r *http.Request) {
	file, err := p.Library.File(chi.URLParam(r, "file"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	query := r.URL.Query()
	audio, _ := strconv.Atoi(query.Get("audio"))
	id, err := p.HLS.Open(r.Context(), file, library.HLSOptions{
		Audio: max(audio, 0), Quality: query.Get("quality"), At: seconds(query.Get("at")),
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"session": id, "url": "/api/v1/hls/" + id + "/index.m3u8"})
}

// HLSPlaylist lists the pieces of a video.
func (p *Player) HLSPlaylist(w http.ResponseWriter, r *http.Request) {
	playlist, err := p.HLS.Playlist(chi.URLParam(r, "session"))
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, playlist)
}

// HLSInit serves the header shared by the pieces of a repacked video.
func (p *Player) HLSInit(w http.ResponseWriter, r *http.Request) {
	header, err := p.HLS.Init(r.Context(), chi.URLParam(r, "session"))
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(header))
}

// HLSPiece serves one piece, waiting until it is converted.
func (p *Player) HLSPiece(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(chi.URLParam(r, "piece"))
	if err != nil {
		writeLibraryError(w, library.ErrNotFound)
		return
	}
	path, err := p.HLS.Piece(r.Context(), chi.URLParam(r, "session"), number)
	serveHLS(w, r, path, err)
}

func serveHLS(w http.ResponseWriter, r *http.Request, path string, err error) {
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	if strings.HasSuffix(path, ".ts") {
		w.Header().Set("Content-Type", "video/mp2t")
	}
	http.ServeFile(w, r, path)
}

// CloseHLS ends a viewing.
func (p *Player) CloseHLS(w http.ResponseWriter, r *http.Request) {
	p.HLS.Close(chi.URLParam(r, "session"))
	w.WriteHeader(http.StatusNoContent)
}

func seconds(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v > 0 && v < 1e6) {
		return 0
	}
	return v
}

func writeLibraryError(w http.ResponseWriter, err error) {
	if errors.Is(err, library.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		writeJSONError(w, http.StatusNotFound, "not found")
		return
	}
	log.Printf("[player] %v", err)
	writeJSONError(w, http.StatusInternalServerError, "internal error")
}
