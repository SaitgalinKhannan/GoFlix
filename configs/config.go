package configs

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"

	"github.com/joho/godotenv"
)

// Config holds all application configuration loaded from the environment.
type Config struct {
	Port               string
	LocalName          string // the server is also http://<LocalName>.local, empty to turn off
	TorrentsStatesFile string
	TorrentsDir        string
	PieceCompletionDir string
	SpeedLimitsFile    string
	ChannelsFile       string // channel numbers and viewing positions
	AudioLanguage      string // preferred sound track, ISO 639-2
	TempDir            string // pieces of films converted for phones
	DownloadLimit      int64  // bytes/s, 0 means unlimited
	UploadLimit        int64  // bytes/s, 0 means unlimited
	// Auth (JWT access/refresh)
	JWTSecret              string
	AuthUsername           string
	AuthPassword           string // plaintext, hashed at startup; empty means no sign-in
	MaxConcurrentDownloads int
}

// LoadConfig loads configuration from a .env file (if present) and environment variables.
func LoadConfig() (*Config, error) {
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, falling back to environment variables or defaults.")
	}

	cfg := &Config{
		DownloadLimit:          envKiBRate("DOWNLOAD_RATE_LIMIT_KIB"),
		UploadLimit:            envKiBRate("UPLOAD_RATE_LIMIT_KIB"),
		JWTSecret:              os.Getenv("JWT_SECRET"),
		AuthUsername:           os.Getenv("AUTH_USERNAME"),
		AuthPassword:           os.Getenv("AUTH_PASSWORD"),
		MaxConcurrentDownloads: envInt("MAX_CONCURRENT_DOWNLOADS", 3),
	}

	// DATA_DIR holds everything; the other paths matter only when set separately.
	dataDir := envOr("DATA_DIR", "/app/data")
	cfg.Port = envOr("PORT", envOr("TORRENT_PORT", "8081"))
	cfg.LocalName = os.Getenv("LOCAL_NAME")
	cfg.TorrentsDir = envOr("TORRENTS_DIR", filepath.Join(dataDir, "torrents"))
	cfg.TorrentsStatesFile = envOr("TORRENTS_STATES_FILE", filepath.Join(dataDir, "torrent_states.json"))
	cfg.PieceCompletionDir = envOr("PIECE_COMPLETION_DIR", filepath.Join(dataDir, "torrent_data"))
	cfg.SpeedLimitsFile = envOr("SPEED_LIMITS_FILE", filepath.Join(dataDir, "speed_limits.json"))
	cfg.ChannelsFile = envOr("CHANNELS_FILE", filepath.Join(dataDir, "channels.json"))
	cfg.AudioLanguage = envOr("AUDIO_LANGUAGE", "rus")
	cfg.TempDir = envOr("TEMP_DIR", os.TempDir())
	if cfg.MaxConcurrentDownloads < 1 {
		cfg.MaxConcurrentDownloads = 1
	}

	// The key of the TV app is derived from it, even without a password.
	if cfg.JWTSecret == "" {
		return nil, fmt.Errorf("JWT_SECRET is required (generate one, e.g. openssl rand -hex 32)")
	}
	if cfg.AuthUsername == "" && cfg.AuthPassword != "" {
		return nil, fmt.Errorf("AUTH_PASSWORD needs AUTH_USERNAME")
	}

	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envKiBRate(key string) int64 {
	v := os.Getenv(key)
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 || n > (1<<63-1)/1024 {
		return 0
	}
	return n * 1024
}

func envInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
