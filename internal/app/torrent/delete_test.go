package torrent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteFilesRemovesUnfinishedDownload(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"film.mkv", "film.mkv.part", "other.mkv"} {
		if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	(&Client{baseDir: base}).DeleteFiles("film.mkv")

	left, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].Name() != "other.mkv" {
		t.Fatalf("unexpected files left: %v", left)
	}
}
