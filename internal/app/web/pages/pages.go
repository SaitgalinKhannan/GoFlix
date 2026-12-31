// Package pages renders the web interface: plain Go templates kept fresh by
// htmx over server-sent events.
package pages

import (
	"GoFlix/internal/app/auth"
	"GoFlix/internal/app/library"
	"GoFlix/internal/app/torrent"
	"GoFlix/internal/app/web/handlers"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

//go:embed static
var staticFiles embed.FS

//go:embed templates/*.html
var templateFiles embed.FS

// Pages serves the web interface.
type Pages struct {
	torrents *torrent.Service
	library  *library.Library
	auth     *auth.Service
	tmpl     *template.Template
	version  string // changes with any static file
}

// New parses the embedded templates.
func New(torrents *torrent.Service, lib *library.Library, authService *auth.Service) (*Pages, error) {
	p := &Pages{torrents: torrents, library: lib, auth: authService}

	hash := sha256.New()
	err := fs.WalkDir(staticFiles, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := staticFiles.ReadFile(path)
		hash.Write(data)
		return err
	})
	if err != nil {
		return nil, err
	}
	p.version = hex.EncodeToString(hash.Sum(nil)[:6])

	p.tmpl, err = template.New("").Funcs(template.FuncMap{
		"asset":      func(name string) string { return "/static/" + name + "?v=" + p.version },
		"json":       func(v any) (string, error) { data, err := json.Marshal(v); return string(data), err },
		"title":      library.Title,
		"bytes":      formatBytes,
		"speed":      formatSpeed,
		"clock":      formatClock,
		"mib":        formatMiB,
		"percent":    formatPercent,
		"meta":       channelMeta,
		"details":    torrentDetails,
		"status":     func(s torrent.Status) string { return statusNames[s] },
		"active":     isActive,
		"totalSpeed": totalSpeed,
	}).ParseFS(templateFiles, "templates/*.html")
	return p, err
}

// Routes registers the pages.
func (p *Pages) Routes(r chi.Router) {
	r.Use(http.NewCrossOriginProtection().Handler)

	r.Get("/static/*", p.static)
	// A service worker controls only pages below its own path.
	r.Get("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, staticFiles, "static/sw.js")
	})
	r.Get("/login", p.loginForm)
	r.Post("/login", p.login)
	r.Post("/logout", p.logout)

	r.Group(func(r chi.Router) {
		r.Use(p.requireSession)
		r.Get("/", p.home)
		r.Get("/events", p.events)
		r.Get("/watch/{id}", p.watch)
		r.Get("/channels/{id}", p.channelDialog)
		r.Post("/channels/{id}", p.saveChannel)
		r.Post("/torrents", p.addTorrent)
		r.Post("/torrents/{id}/start", p.torrentAction((*torrent.Service).StartSeeding))
		r.Post("/torrents/{id}/stop", p.torrentAction((*torrent.Service).StopSeeding))
		r.Post("/torrents/{id}/recheck", p.torrentAction((*torrent.Service).Recheck))
		r.Get("/torrents/{id}/delete", p.deleteDialog)
		r.Post("/torrents/{id}/delete", p.deleteTorrent)
		r.Get("/limits", p.limitsDialog)
		r.Post("/limits", p.saveLimits)
	})
}

func (p *Pages) static(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("v") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	if strings.HasSuffix(r.URL.Path, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	http.FileServerFS(staticFiles).ServeHTTP(w, r)
}

func (p *Pages) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.auth.HasSession(r) {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", "/login")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	})
}

func (p *Pages) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := p.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("[pages] %s: %v", name, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

type toast struct {
	Text string
	Bad  bool
}

func (p *Pages) fail(w http.ResponseWriter, status int, text string) {
	p.render(w, status, "toast", toast{Text: text, Bad: true})
}

type loginView struct{ Username, Error string }

func (p *Pages) loginForm(w http.ResponseWriter, r *http.Request) {
	if p.auth.HasSession(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	p.render(w, http.StatusOK, "login", loginView{})
}

func (p *Pages) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	username := r.FormValue("username")
	if err := p.auth.VerifyCredentials(username, r.FormValue("password")); err != nil {
		p.render(w, http.StatusUnauthorized, "login", loginView{Username: username, Error: "Логин или пароль не подходят."})
		return
	}
	if err := p.auth.SetSession(w, r); err != nil {
		log.Printf("[pages] session: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (p *Pages) logout(w http.ResponseWriter, r *http.Request) {
	p.auth.ClearSession(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

var magnetRe = regexp.MustCompile(`magnet:\?\S+`)

func (p *Pages) home(w http.ResponseWriter, r *http.Request) {
	// Links shared from other apps on the phone arrive as query parameters.
	query := r.URL.Query()
	shared := query.Get("url") + " " + query.Get("text") + " " + query.Get("title")
	p.render(w, http.StatusOK, "home", map[string]any{
		"Channels": p.library.Channels(),
		"Torrents": p.torrents.List(),
		"Magnet":   magnetRe.FindString(shared),
		"Password": !p.auth.Open(),
	})
}

// events pushes fresh fragments, only the ones that changed.
func (p *Pages) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	control := http.NewResponseController(w)

	updates, _ := p.torrents.Subscribe()
	defer p.torrents.Unsubscribe(updates)
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	sent := map[string]string{}
	send := func(name string, data any) error {
		var buf bytes.Buffer
		if err := p.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
			return err
		}
		if html := buf.String(); html != sent[name] {
			sent[name] = html
			lines := strings.ReplaceAll(strings.TrimSpace(html), "\n", "\ndata: ")
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, lines); err != nil {
				return err
			}
		}
		return nil
	}
	for {
		list := p.torrents.List()
		if err := errors.Join(send("speed", list), send("torrents", list), send("channels", p.library.Channels()), control.Flush()); err != nil {
			return
		}
		select {
		case <-updates:
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

func (p *Pages) watch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	channels := p.library.Channels()
	for i, ch := range channels {
		if ch.ID == id {
			n := len(channels)
			p.render(w, http.StatusOK, "watch", map[string]any{
				"Channel": ch, "Previous": channels[(i+n-1)%n].ID, "Next": channels[(i+1)%n].ID,
			})
			return
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (p *Pages) channelDialog(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ch, err := p.library.Channel(id)
	if err != nil {
		p.fail(w, http.StatusNotFound, "Этого канала уже нет.")
		return
	}
	episodes, audio, err := p.library.Options(id)
	if err != nil {
		p.fail(w, http.StatusNotFound, "Этого канала уже нет.")
		return
	}
	p.render(w, http.StatusOK, "channel-dialog", map[string]any{"Channel": ch, "Episodes": episodes, "Audio": audio})
}

func (p *Pages) saveChannel(w http.ResponseWriter, r *http.Request) {
	audio, err := strconv.Atoi(r.FormValue("audio"))
	if err != nil {
		audio = -1
	}
	err = p.library.Configure(chi.URLParam(r, "id"), library.Settings{
		Title:   strings.TrimSpace(r.FormValue("title")),
		File:    r.FormValue("file"),
		Audio:   audio,
		Restart: r.FormValue("restart") != "",
	})
	if errors.Is(err, library.ErrNotFound) {
		p.fail(w, http.StatusNotFound, "Этого канала уже нет.")
		return
	}
	if err != nil {
		log.Printf("[pages] save channel: %v", err)
		p.fail(w, http.StatusInternalServerError, "Не получилось сохранить.")
		return
	}
	w.WriteHeader(http.StatusOK) // the empty answer closes the dialog
}

func (p *Pages) addTorrent(w http.ResponseWriter, r *http.Request) {
	status, err := handlers.AddFromForm(p.torrents, w, r)
	if err != nil {
		log.Printf("[pages] add torrent: %v", err)
		text := "Не получилось добавить: " + err.Error()
		if errors.Is(err, handlers.ErrNothingToAdd) {
			text = "Вставь magnet-ссылку или выбери файл .torrent."
		}
		p.fail(w, http.StatusBadRequest, text)
		return
	}
	p.render(w, http.StatusOK, "toast", toast{Text: "Качаю «" + library.Title(status.Name) + "»"})
}

func (p *Pages) torrentAction(action func(*torrent.Service, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(p.torrents, chi.URLParam(r, "id")); err != nil {
			p.fail(w, http.StatusConflict, "Не получилось: "+err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *Pages) deleteDialog(w http.ResponseWriter, r *http.Request) {
	status, err := p.torrents.Get(chi.URLParam(r, "id"))
	if err != nil {
		p.fail(w, http.StatusNotFound, "Этой закачки уже нет.")
		return
	}
	p.render(w, http.StatusOK, "delete-dialog", status)
}

func (p *Pages) deleteTorrent(w http.ResponseWriter, r *http.Request) {
	if err := p.torrents.Delete(chi.URLParam(r, "id"), r.FormValue("files") != ""); err != nil {
		p.fail(w, http.StatusInternalServerError, "Не получилось удалить: "+err.Error())
		return
	}
	// Drop the channel right away instead of waiting for the next rescan.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	defer cancel()
	if err := p.library.Scan(ctx); err != nil {
		log.Printf("[pages] rescan: %v", err)
	}
	w.WriteHeader(http.StatusOK)
}

func (p *Pages) limitsDialog(w http.ResponseWriter, _ *http.Request) {
	p.render(w, http.StatusOK, "limits-dialog", p.torrents.SpeedLimits())
}

func (p *Pages) saveLimits(w http.ResponseWriter, r *http.Request) {
	download, err1 := parseMiB(r.FormValue("download"))
	upload, err2 := parseMiB(r.FormValue("upload"))
	if err := errors.Join(err1, err2); err != nil {
		p.fail(w, http.StatusBadRequest, "Нужны числа, например 1,5.")
		return
	}
	if err := p.torrents.SetSpeedLimits(torrent.SpeedLimits{Download: download, Upload: upload}); err != nil {
		log.Printf("[pages] speed limits: %v", err)
		p.fail(w, http.StatusInternalServerError, "Не получилось сохранить.")
		return
	}
	w.WriteHeader(http.StatusOK)
}
