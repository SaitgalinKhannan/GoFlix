package torrent

import (
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/storage"
)

func TestFilesWithoutMetadata(t *testing.T) {
	base := t.TempDir()
	completion := storage.NewMapPieceCompletion()
	cfg := torrent.NewDefaultClientConfig()
	cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{
		ClientBaseDir:   base,
		PieceCompletion: completion,
	})
	cfg.DisableTrackers = true
	cfg.NoDHT = true
	cfg.DisablePEX = true
	cfg.ListenPort = 0

	c, err := newClient(cfg, base, filepath.Join(base, "torrent_data"),
		filepath.Join(base, "speed_limits.json"), SpeedLimits{}, completion)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	const hash = "710b6bf751ffaa298bf7cd32519708d07d46a65e"
	if _, _, err := c.addMagnet("magnet:?xt=urn:btih:" + hash); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Files(hash); err == nil {
		t.Fatal("expected an error while metadata is not available yet")
	}
}
