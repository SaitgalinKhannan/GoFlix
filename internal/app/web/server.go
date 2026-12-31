package web

import (
	"GoFlix/configs"
	"GoFlix/internal/app/auth"
	"GoFlix/internal/app/library"
	"GoFlix/internal/app/torrent"
	"GoFlix/internal/app/web/handlers"
	"GoFlix/internal/app/web/pages"
	"GoFlix/internal/pkg/httphelpers"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

// Server is the HTTP server exposing the torrent-service API.
type Server struct {
	httpServer     *http.Server
	torrentService *torrent.Service
	authService    *auth.Service
	player         *handlers.Player
	pages          *pages.Pages
	config         *configs.Config
}

// NewServer creates a new web server.
func NewServer(cfg *configs.Config, torrentService *torrent.Service, authService *auth.Service, lib *library.Library, hls *library.HLS) (*Server, error) {
	webPages, err := pages.New(torrentService, lib, authService)
	if err != nil {
		return nil, err
	}
	return &Server{
		torrentService: torrentService,
		authService:    authService,
		player:         &handlers.Player{Library: lib, HLS: hls},
		pages:          webPages,
		config:         cfg,
	}, nil
}

// SetupRouter builds the HTTP router.
func (s *Server) SetupRouter() http.Handler {
	router := chi.NewRouter()

	// Global middleware
	router.Use(middleware.RequestID, middleware.RealIP, middleware.Recoverer)
	router.Use(cors.Handler(cors.Options{
		// The TV app runs from a file:// origin. Cookies are never accepted
		// cross-origin, so other sites gain nothing from the open policy.
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"*"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	router.Use(OnlyHome(s.authService))

	// Players: the TV, the desktop app, phones. Not logged, because player URLs
	// carry the device token.
	router.Group(func(v1 chi.Router) {
		v1.Use(CanWatch(s.authService))
		v1.Get("/api/v1/channels", s.player.Channels)
		v1.Post("/api/v1/channels/progress", s.player.Report)
		v1.Get("/api/v1/channels/{id}/options", s.player.Options)
		v1.Post("/api/v1/channels/{id}/options", s.player.SetOptions)
		v1.Get("/api/v1/media/{file}", s.player.File)
		v1.Head("/api/v1/media/{file}", s.player.File)
		v1.Get("/api/v1/media/{file}/convert", s.player.Convert)
		v1.Head("/api/v1/media/{file}/convert", s.player.Convert)
		v1.Get("/api/v1/media/{file}/keyframe", s.player.Keyframe)
		v1.Post("/api/v1/media/{file}/hls", s.player.OpenHLS)
		v1.Get("/api/v1/hls/{session}/index.m3u8", s.player.HLSPlaylist)
		v1.Get("/api/v1/hls/{session}/init.mp4", s.player.HLSInit)
		v1.Get("/api/v1/hls/{session}/{piece:[0-9]+}.ts", s.player.HLSPiece)
		v1.Get("/api/v1/hls/{session}/{piece:[0-9]+}.m4s", s.player.HLSPiece)
		v1.Post("/api/v1/hls/{session}/close", s.player.CloseHLS)
	})

	router.Group(s.loggedRoutes)
	return router
}

func (s *Server) loggedRoutes(router chi.Router) {
	router.Use(middleware.Logger)

	// Web interface
	router.Group(s.pages.Routes)

	// Public auth endpoints — no token required.
	router.Route("/api/v1/auth", func(a chi.Router) {
		a.Use(httphelpers.ErrorHandler)
		a.Post("/login", handlers.LoginHandler(s.authService))
		a.Post("/refresh", handlers.RefreshHandler(s.authService))
	})

	// API v1 — authenticated (JWT access token)
	router.Route("/api/v1", func(v1 chi.Router) {
		v1.Use(httphelpers.ErrorHandler)
		v1.Use(JWTAuth(s.authService))

		v1.Route("/torrents", func(r chi.Router) {
			r.Get("/", handlers.GetTorrentsHandler(s.torrentService))
			r.Post("/", handlers.AddTorrentHandler(s.torrentService))
			r.Get("/{id}", handlers.GetTorrentHandler(s.torrentService))
			r.Delete("/{id}", handlers.DeleteTorrentHandler(s.torrentService))
			r.Post("/{id}/start", handlers.StartSeedingHandler(s.torrentService))
			r.Post("/{id}/stop", handlers.StopSeedingHandler(s.torrentService))
			r.Post("/{id}/recheck", handlers.RecheckHandler(s.torrentService))
		})

		v1.Get("/settings/speed-limits", handlers.GetSpeedLimitsHandler(s.torrentService))
		v1.Put("/settings/speed-limits", handlers.SetSpeedLimitsHandler(s.torrentService))

		v1.Get("/events", handlers.SSEHandler(s.torrentService))
		v1.Get("/player-token", handlers.PlayerTokenHandler(s.authService))
	})

	// Misc endpoints: only the health check is public.
	router.Route("/api", func(api chi.Router) {
		api.Use(middleware.Timeout(30*time.Second), httphelpers.ErrorHandler)
		api.Get("/health", handlers.HealthCheck())
		api.Group(func(files chi.Router) {
			files.Use(JWTAuth(s.authService))
			files.Get("/files/tree", handlers.GetFilesTreeHandler(s.config))
			files.Get("/files", handlers.GetFilesHandler(s.config))
		})
	})
}

// Start runs the HTTP server. Canceling ctx ends event streams and conversions.
func (s *Server) Start(ctx context.Context) error {
	router := s.SetupRouter()

	s.httpServer = &http.Server{
		Addr:        ":" + s.config.Port,
		Handler:     router,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	log.Printf("Server starting at :%s", s.config.Port)
	if s.config.LocalName != "" && s.config.Port != "80" {
		// So that the name can be typed without a port.
		if short, err := net.Listen("tcp", ":80"); err != nil {
			log.Printf("Port 80 is not available, the name needs :%s after it: %v", s.config.Port, err)
		} else {
			go func() { _ = s.httpServer.Serve(short) }()
		}
	}

	if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops the HTTP server and cuts connections still busy at the deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	log.Println("Shutting down HTTP server...")
	if s.httpServer != nil {
		if err := s.httpServer.Shutdown(ctx); err != nil {
			return errors.Join(err, s.httpServer.Close())
		}
	}
	return nil
}
