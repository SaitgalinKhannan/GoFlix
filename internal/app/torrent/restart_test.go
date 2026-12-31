package torrent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// testService starts the service on dir the way the server does, but cut off
// from the internet: only torrents of the same test can be peers.
func testService(t *testing.T, dir string) (*Service, func()) {
	t.Helper()
	films := filepath.Join(dir, "torrents")
	completion := storage.NewMapPieceCompletion()
	config := torrent.NewDefaultClientConfig()
	config.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: films, PieceCompletion: completion})
	config.DownloadRateLimiter, config.UploadRateLimiter = newRateLimiter(0), newRateLimiter(0)
	config.Seed = true
	config.NoDHT, config.DisableTrackers, config.NoDefaultPortForwarding = true, true, true
	config.DisableUTP, config.DisableIPv6 = true, true
	config.ListenHost = torrent.LoopbackListenHost
	config.ListenPort = 0
	client, err := newClient(config, films, filepath.Join(dir, "torrent_data"), filepath.Join(dir, "limits.json"), SpeedLimits{}, completion)
	if err != nil {
		t.Fatal(err)
	}
	state := NewStateManager(filepath.Join(dir, "states.json"))
	ctx, cancel := context.WithCancel(context.Background())
	service := NewService(client, state, NewStatusHub(), 3)
	service.StartBackgroundWorkers(ctx)
	return service, func() {
		cancel()
		client.tClient.Close()
		state.Stop()
	}
}

func waitStatus(t *testing.T, s *Service, infoHash string, want Status) *TorrentStatus {
	t.Helper()
	var got *TorrentStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = s.statusOf(infoHash); got != nil && got.Status == want {
			return got
		}
	}
	t.Fatalf("status is %+v, want %q", got, want)
	return nil
}

// film writes a finished film and its .torrent file.
func film(t *testing.T, dir string) (torrentFile, magnet, infoHash string) {
	t.Helper()
	path := filepath.Join(dir, "torrents", "film.mkv")
	writeFile(t, path, bytes.Repeat([]byte("goflix "), 40_000))
	return describe(t, path)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// describe writes the .torrent file of a film or a folder.
func describe(t *testing.T, path string) (torrentFile, magnet, infoHash string) {
	t.Helper()
	info := metainfo.Info{PieceLength: 1 << 15}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: bencode.MustMarshal(info)}
	torrentFile = filepath.Join(t.TempDir(), "x.torrent")
	file, err := os.Create(torrentFile)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := mi.Write(file); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes().HexString()
	return torrentFile, "magnet:?xt=urn:btih:" + hash + "&dn=" + info.Name, hash
}

func TestRestartWithoutPeersChecksFilm(t *testing.T) {
	dir := t.TempDir()
	torrentFile, magnet, hash := film(t, dir)

	service, stop := testService(t, dir)
	if _, err := service.AddFile(torrentFile, magnet); err != nil {
		t.Fatal(err)
	}
	stop()

	service, stop = testService(t, dir)
	defer stop()
	if got := waitStatus(t, service, hash, StatusSeeding); got.Progress != 1 {
		t.Errorf("progress is %v, want 1", got.Progress)
	}

	if err := service.Delete(hash, true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"torrents/film.mkv", "torrent_data/" + hash + ".torrent"} {
		if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", path, err)
		}
	}
}

// Torrents of older versions have no saved metadata.
func TestWaitingForMetadataIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	torrentFile, magnet, hash := film(t, dir)
	now := time.Now()
	const unknown = "0123456789abcdef0123456789abcdef01234567"
	state := NewStateManager(filepath.Join(dir, "states.json"))
	state.Add(&storedTorrent{InfoHash: hash, Name: "film.mkv", Magnet: magnet, Size: 280_000, AddedAt: now, CompletedAt: &now, Seeding: true})
	// Its link carries the name of the other film.
	state.Add(&storedTorrent{InfoHash: unknown, Name: "film.mkv", Magnet: "magnet:?xt=urn:btih:" + unknown + "&dn=film.mkv", AddedAt: now, Seeding: true})
	state.Stop()

	service, stop := testService(t, dir)
	defer stop()
	if got := waitStatus(t, service, hash, StatusCompleted); got.Progress != 1 || got.Size != 280_000 || got.Error != "" {
		t.Errorf("finished film looks like %+v", got)
	}
	waitStatus(t, service, unknown, StatusMetadata)

	if err := service.Delete(unknown, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "torrents", "film.mkv")); err != nil {
		t.Errorf("deleting an unknown torrent touched another film: %v", err)
	}

	// The metadata arrives later: the check goes on by itself.
	mi, err := metainfo.LoadFromFile(torrentFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.client.tClient.AddTorrent(mi); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, service, hash, StatusSeeding)
}

func waitChecked(t *testing.T, s *Service, infoHash string, files int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if st, ok := s.state.Get(infoHash); ok && len(st.Checked) == files {
			return
		}
	}
	t.Fatalf("want %d checked files", files)
}

// damage changes a file. Unless it is noticeable, size and time stay the same.
func damage(t *testing.T, path string, noticeable bool) {
	t.Helper()
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	modTime := stat.ModTime()
	if noticeable {
		modTime = modTime.Add(time.Second)
	}
	if err := os.Chmod(path, 0o600); err != nil { // downloaded files are read-only
		t.Fatal(err)
	}
	writeFile(t, path, bytes.Repeat([]byte("damage!"), int(stat.Size())/7))
	if err := os.Chtimes(path, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

// The library takes a file with the right name for complete without reading it.
func TestAddingChecksFilesFoundOnDisk(t *testing.T) {
	dir := t.TempDir()
	torrentFile, magnet, hash := film(t, dir)
	damage(t, filepath.Join(dir, "torrents", "film.mkv"), false)

	service, stop := testService(t, dir)
	defer stop()
	added, err := service.AddFile(torrentFile, magnet)
	if err != nil {
		t.Fatal(err)
	}
	if added.Status == StatusSeeding {
		t.Error("a file nobody has read is reported as right")
	}
	waitStatus(t, service, hash, StatusDownloading)
	if st, _ := service.state.Get(hash); st.CompletedAt != nil || len(st.Checked) != 0 {
		t.Errorf("a damaged film is remembered as %+v", st)
	}
}

func TestDownloadedFilmIsNotReadAgain(t *testing.T) {
	from, dir := t.TempDir(), t.TempDir()
	torrentFile, magnet, hash := film(t, from)
	seeder, stopSeeder := testService(t, from)
	defer stopSeeder()
	if _, err := seeder.AddFile(torrentFile, magnet); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, seeder, hash, StatusSeeding)

	service, stop := testService(t, dir)
	if _, err := service.AddFile(torrentFile, magnet); err != nil {
		t.Fatal(err)
	}
	id, err := parseHash(hash)
	if err != nil {
		t.Fatal(err)
	}
	downloading, _ := service.client.tClient.Torrent(id)
	downloading.AddClientPeer(seeder.client.tClient)
	waitStatus(t, service, hash, StatusSeeding)
	waitChecked(t, service, hash, 1)
	stop()

	// Trusting silent damage proves that the film is not read.
	damage(t, filepath.Join(dir, "torrents", "film.mkv"), false)
	service, stop = testService(t, dir)
	defer stop()
	waitStatus(t, service, hash, StatusSeeding)
}

func TestRestartReadsOnlyChangedFiles(t *testing.T) {
	dir := t.TempDir()
	series := filepath.Join(dir, "torrents", "series")
	const size = 7 << 15 // whole pieces, so every episode has its own
	for _, name := range []string{"1.mkv", "2.mkv", "3.mkv"} {
		writeFile(t, filepath.Join(series, name), bytes.Repeat([]byte(name[:1]+" part "), size/7))
	}
	torrentFile, magnet, hash := describe(t, series)

	service, stop := testService(t, dir)
	if _, err := service.AddFile(torrentFile, magnet); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, service, hash, StatusSeeding)
	waitChecked(t, service, hash, 3)
	stop()

	// Silent damage shows which files are read: only there it is noticed.
	damage(t, filepath.Join(series, "1.mkv"), false)
	damage(t, filepath.Join(series, "2.mkv"), true)
	service, stop = testService(t, dir)
	waitChecked(t, service, hash, 2)
	if got := service.statusOf(hash); got.Downloaded != 2*size {
		t.Errorf("%d bytes look right, want %d: episode 1 is trusted, 2 is damaged", got.Downloaded, 2*size)
	}
	stop()

	// Nothing has changed since then, but episode 2 is still not right.
	service, stop = testService(t, dir)
	defer stop()
	if got := waitStatus(t, service, hash, StatusDownloading); got.Downloaded != 2*size {
		t.Errorf("%d bytes look right after the second restart, want %d", got.Downloaded, 2*size)
	}

	// The button reads everything.
	if err := service.Recheck(hash); err != nil {
		t.Fatal(err)
	}
	waitChecked(t, service, hash, 1)
	if got := service.statusOf(hash); got.Downloaded != size {
		t.Errorf("%d bytes look right after a full check, want %d", got.Downloaded, size)
	}
}
