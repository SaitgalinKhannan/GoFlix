package configs

import "testing"

func TestPathsFollowDataDir(t *testing.T) {
	t.Chdir(t.TempDir()) // no .env here
	for key, value := range map[string]string{
		"JWT_SECRET": "s", "AUTH_USERNAME": "u", "AUTH_PASSWORD": "p",
		"DATA_DIR": "/films", "TORRENT_PORT": "9000", "PORT": "", "TORRENTS_DIR": "", "CHANNELS_FILE": "/elsewhere/c.json",
	} {
		t.Setenv(key, value)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TorrentsDir != "/films/torrents" || cfg.ChannelsFile != "/elsewhere/c.json" || cfg.Port != "9000" {
		t.Errorf("got films %q, channels %q, port %q", cfg.TorrentsDir, cfg.ChannelsFile, cfg.Port)
	}
	t.Setenv("PORT", "8081") // the container sets its own port
	t.Setenv("DATA_DIR", "")
	if cfg, _ = LoadConfig(); cfg.Port != "8081" || cfg.TorrentsDir != "/app/data/torrents" {
		t.Errorf("in a container: port %q, films %q", cfg.Port, cfg.TorrentsDir)
	}
}
