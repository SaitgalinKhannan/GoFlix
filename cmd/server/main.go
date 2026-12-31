package main

import (
	"GoFlix/configs"
	"GoFlix/internal/app/auth"
	"GoFlix/internal/app/library"
	"GoFlix/internal/app/localname"
	"GoFlix/internal/app/torrent"
	"GoFlix/internal/app/web"
	"context"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"
)

func main() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Main panic recovered: %v\n%s", r, debug.Stack())
		}
	}()

	cfg, err := configs.LoadConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	log.Printf("Config loaded:")
	log.Printf("  Port: %s", cfg.Port)
	log.Printf("  TorrentsStatesFile: %s", cfg.TorrentsStatesFile)
	log.Printf("  TorrentsDir: %s", cfg.TorrentsDir)
	log.Printf("  PieceCompletionDir: %s", cfg.PieceCompletionDir)
	log.Printf("  SpeedLimitsFile: %s", cfg.SpeedLimitsFile)
	log.Printf("  Initial rate limits: download=%d B/s upload=%d B/s", cfg.DownloadLimit, cfg.UploadLimit)
	log.Printf("  MaxConcurrentDownloads: %d", cfg.MaxConcurrentDownloads)
	if cfg.AuthPassword == "" {
		log.Printf("  No password: everybody at home may come in")
	} else {
		log.Printf("  Auth user: %s", cfg.AuthUsername)
	}

	// Every background job watches the same context, so one signal stops them all.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Persisted torrent state
	if err := torrent.InitStateFile(cfg.TorrentsStatesFile); err != nil {
		log.Fatalf("Failed to init torrent states file: %v", err)
	}

	// Torrent client
	torrentClient, err := torrent.NewClient(
		cfg.TorrentsDir,
		cfg.PieceCompletionDir,
		cfg.SpeedLimitsFile,
		torrent.SpeedLimits{Download: cfg.DownloadLimit, Upload: cfg.UploadLimit},
	)
	if err != nil {
		log.Fatal("Failed to init torrent client:", err)
	}

	stateManager := torrent.NewStateManager(cfg.TorrentsStatesFile)
	statusHub := torrent.NewStatusHub()
	torrentService := torrent.NewService(torrentClient, stateManager, statusHub, cfg.MaxConcurrentDownloads)

	// Channels: finished films show up right away, not at the next rescan.
	lib, err := library.New(cfg.TorrentsDir, cfg.ChannelsFile, cfg.AudioLanguage)
	if err != nil {
		log.Fatalf("Failed to load channels: %v", err)
	}
	hls, err := library.NewHLS(cfg.TempDir)
	if err != nil {
		log.Fatalf("Failed to prepare the temporary folder: %v", err)
	}
	hlsDone := make(chan struct{})
	go lib.Run(ctx)
	go func() {
		defer close(hlsDone)
		hls.Run(ctx)
	}()
	go func() {
		for t := range stateManager.CompletedChan() {
			log.Printf("Torrent download completed: %s", t.Name)
			if err := lib.Scan(ctx); err != nil && ctx.Err() == nil {
				log.Printf("Failed to update channels: %v", err)
			}
		}
	}()

	// Background workers (broadcaster + scheduler)
	torrentService.StartBackgroundWorkers(ctx)

	// Auth: hash the configured password once at startup.
	passwordHash := ""
	if cfg.AuthPassword != "" {
		if passwordHash, err = auth.HashPassword(cfg.AuthPassword); err != nil {
			log.Fatalf("Failed to hash password: %v", err)
		}
	}
	authService := auth.NewService(cfg.AuthUsername, passwordHash, []byte(cfg.JWTSecret), []byte("goflix"))

	server, err := web.NewServer(cfg, torrentService, authService, lib, hls)
	if err != nil {
		log.Fatalf("Failed to prepare the web interface: %v", err)
	}

	if cfg.LocalName != "" {
		go localname.Announce(ctx, cfg.LocalName)
	}

	serverErr := make(chan error, 1)
	go func() { serverErr <- server.Start(ctx) }()

	exitCode := 0
	select {
	case err := <-serverErr:
		log.Printf("Server failed: %v", err)
		exitCode = 1
		stop()
	case <-ctx.Done():
	}
	log.Println("Shutting down...")

	// Somebody may be in the middle of a film: do not wait for its end.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP server Shutdown: %v", err)
	}
	<-hlsDone
	if err := torrentClient.Close(); err != nil {
		log.Printf("Error closing torrent client: %v", err)
	}
	stateManager.Stop()
	os.Exit(exitCode)
}
