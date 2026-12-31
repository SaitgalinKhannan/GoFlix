package torrent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

var _ io.Closer = (*Client)(nil)

// Client wraps anacrolix/torrent client and tracks per-torrent byte counters
// so download/upload speeds can be derived between ticks.
type Client struct {
	tClient         *torrent.Client
	baseDir         string
	metainfoDir     string // <infoHash>.torrent of every known torrent
	pieceCompletion storage.PieceCompletion

	mu       sync.Mutex
	samples  map[string]*speedTracker // keyed by infoHash
	paused   map[string]bool          // infoHash → paused (DisallowData* called)
	checking map[string]bool          // infoHash → local data is being hash-checked
	unread   map[string]bool          // infoHash → its files were found on the disk and never checked

	limitMu         sync.RWMutex
	speedLimits     SpeedLimits
	speedLimitsFile string
	downloadLimiter *rate.Limiter
	uploadLimiter   *rate.Limiter
}

// speedTracker smooths download/upload speed using exponential moving average,
// so the displayed value doesn't jump wildly between ticks (torrents download
// in bursts as pieces complete).
type speedTracker struct {
	lastDownloaded int64
	lastUploaded   int64
	lastAt         time.Time
	smoothedDL     float64
	smoothedUL     float64
	hasLast        bool
}

// alpha controls smoothing: smaller = smoother/slower to react. 0.15 means
// each new sample contributes 15% to the displayed value.
const alpha = 0.15

func newSpeedTracker() *speedTracker {
	return &speedTracker{}
}

// record takes an absolute byte count and returns the smoothed speed (bytes/s).
func (st *speedTracker) record(dl, ul int64, at time.Time) (dlSpeed, ulSpeed int64) {
	if !st.hasLast {
		st.lastDownloaded = dl
		st.lastUploaded = ul
		st.lastAt = at
		st.hasLast = true
		return 0, 0
	}
	elapsed := at.Sub(st.lastAt).Seconds()
	if elapsed <= 0 {
		return int64(st.smoothedDL), int64(st.smoothedUL)
	}

	// Instantaneous speed for this tick.
	instDL := float64(dl-st.lastDownloaded) / elapsed
	instUL := float64(ul-st.lastUploaded) / elapsed
	if instDL < 0 {
		instDL = 0
	}
	if instUL < 0 {
		instUL = 0
	}

	// Exponential moving average.
	st.smoothedDL = alpha*instDL + (1-alpha)*st.smoothedDL
	st.smoothedUL = alpha*instUL + (1-alpha)*st.smoothedUL

	st.lastDownloaded = dl
	st.lastUploaded = ul
	st.lastAt = at

	return int64(st.smoothedDL), int64(st.smoothedUL)
}

// current returns the last smoothed speeds without recording a new sample.
func (st *speedTracker) current() (dlSpeed, ulSpeed int64) {
	return int64(st.smoothedDL), int64(st.smoothedUL)
}

// NewClient creates a new torrent client downloading into clientBaseDir.
func NewClient(clientBaseDir, metainfoDir, speedLimitsFile string, defaults SpeedLimits) (*Client, error) {
	if err := os.MkdirAll(clientBaseDir, 0o700); err != nil {
		return nil, err
	}
	limits, err := loadSpeedLimits(speedLimitsFile, defaults)
	if err != nil {
		return nil, fmt.Errorf("load speed limits: %w", err)
	}
	downloadLimiter := newRateLimiter(limits.Download)
	uploadLimiter := newRateLimiter(limits.Upload)

	// Avoid carrying stale completion flags across restarts. The service runs an
	// explicit VerifyDataContext pass for every restored torrent before it lets
	// the torrent transfer data again.
	pieceCompletion := storage.NewMapPieceCompletion()

	opts := storage.NewFileClientOpts{
		ClientBaseDir:   clientBaseDir,
		PieceCompletion: pieceCompletion,
	}

	config := torrent.NewDefaultClientConfig()
	config.DefaultStorage = storage.NewFileOpts(opts)
	config.DownloadRateLimiter = downloadLimiter
	config.UploadRateLimiter = uploadLimiter
	// anacrolix defaults Seed to false, which stops altruistic uploads once a
	// torrent no longer needs data. GoFlix keeps completed torrents available
	// until the user explicitly stops them.
	config.Seed = true

	return newClient(config, clientBaseDir, metainfoDir, speedLimitsFile, limits, pieceCompletion)
}

func newClient(
	config *torrent.ClientConfig,
	clientBaseDir, metainfoDir, speedLimitsFile string,
	limits SpeedLimits,
	pieceCompletion storage.PieceCompletion,
) (*Client, error) {
	tClient, err := torrent.NewClient(config)
	if err != nil {
		return nil, err
	}

	return &Client{
		tClient:         tClient,
		baseDir:         clientBaseDir,
		metainfoDir:     metainfoDir,
		pieceCompletion: pieceCompletion,
		samples:         make(map[string]*speedTracker),
		paused:          make(map[string]bool),
		checking:        make(map[string]bool),
		unread:          make(map[string]bool),
		speedLimits:     limits,
		speedLimitsFile: speedLimitsFile,
		downloadLimiter: config.DownloadRateLimiter,
		uploadLimiter:   config.UploadRateLimiter,
	}, nil
}

func newRateLimiter(bytesPerSecond int64) *rate.Limiter {
	limit := rate.Inf
	if bytesPerSecond > 0 {
		limit = rate.Limit(bytesPerSecond)
	}
	// anacrolix can read or write blocks up to 1 MiB. A smaller burst can make
	// WaitN reject a transfer instead of merely delaying it.
	return rate.NewLimiter(limit, 1<<20)
}

func loadSpeedLimits(path string, defaults SpeedLimits) (SpeedLimits, error) {
	if err := validateSpeedLimits(defaults); err != nil {
		return SpeedLimits{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return SpeedLimits{}, err
	}
	var limits SpeedLimits
	if err := json.Unmarshal(data, &limits); err != nil {
		return SpeedLimits{}, err
	}
	if err := validateSpeedLimits(limits); err != nil {
		return SpeedLimits{}, err
	}
	return limits, nil
}

func validateSpeedLimits(limits SpeedLimits) error {
	if limits.Download < 0 || limits.Upload < 0 {
		return errors.New("speed limits cannot be negative")
	}
	return nil
}

// SpeedLimits returns the current client-wide rate limits.
func (c *Client) SpeedLimits() SpeedLimits {
	c.limitMu.RLock()
	defer c.limitMu.RUnlock()
	return c.speedLimits
}

// SetSpeedLimits atomically persists and applies client-wide rate limits.
func (c *Client) SetSpeedLimits(limits SpeedLimits) error {
	if err := validateSpeedLimits(limits); err != nil {
		return err
	}
	c.limitMu.Lock()
	defer c.limitMu.Unlock()
	if err := saveSpeedLimits(c.speedLimitsFile, limits); err != nil {
		return fmt.Errorf("persist speed limits: %w", err)
	}
	setRateLimit(c.downloadLimiter, limits.Download)
	setRateLimit(c.uploadLimiter, limits.Upload)
	c.speedLimits = limits
	return nil
}

func setRateLimit(limiter *rate.Limiter, bytesPerSecond int64) {
	if bytesPerSecond == 0 {
		limiter.SetLimit(rate.Inf)
		return
	}
	limiter.SetLimit(rate.Limit(bytesPerSecond))
}

func saveSpeedLimits(path string, limits SpeedLimits) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".speed-limits-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := file.Name()
	defer os.Remove(tmpPath)
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(limits); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// BaseDir returns the directory the client downloads into.
func (c *Client) BaseDir() string {
	return c.baseDir
}

// parseHash safely converts a hex infohash into a metainfo.Hash, returning an
// error instead of panicking on malformed input.
func parseHash(infoHash string) (metainfo.Hash, error) {
	var hash metainfo.Hash
	if err := hash.FromHexString(infoHash); err != nil {
		return metainfo.Hash{}, fmt.Errorf("invalid infohash %q: %w", infoHash, err)
	}
	return hash, nil
}

// HasTorrent reports whether a torrent with the given infoHash is active.
func (c *Client) HasTorrent(infoHash string) bool {
	hash, err := parseHash(infoHash)
	if err != nil {
		return false
	}
	_, ok := c.tClient.Torrent(hash)
	return ok
}

// errNoMetadata means nobody has told yet what is inside the torrent.
var errNoMetadata = errors.New("no peer has sent the torrent metadata yet")

// metadataPatience is how long a request may wait for the metadata.
const metadataPatience = 15 * time.Second

// addMagnet adds a torrent, or returns the one already in the client. With its
// metadata saved earlier the torrent is ready at once, without any peers.
func (c *Client) addMagnet(magnet string) (t *torrent.Torrent, isNew bool, err error) {
	spec, err := c.magnetSpec(magnet)
	if err != nil {
		return nil, false, err
	}
	return c.tClient.AddTorrentSpec(spec)
}

// magnetSpec reads a magnet link and adds the metadata saved for it, if any.
func (c *Client) magnetSpec(magnet string) (*torrent.TorrentSpec, error) {
	spec, err := torrent.TorrentSpecFromMagnetUri(magnet)
	if err != nil {
		return nil, err
	}
	mi, err := metainfo.LoadFromFile(c.metainfoPath(spec.InfoHash))
	switch {
	case err == nil && mi.HashInfoBytes() == spec.InfoHash:
		spec.InfoBytes = mi.InfoBytes
	case err == nil:
		log.Printf("[client] saved metadata of %s is damaged, asking peers", spec.InfoHash)
	case !errors.Is(err, os.ErrNotExist):
		log.Printf("[client] cannot read saved metadata of %s: %v", spec.InfoHash, err)
	}
	return spec, nil
}

func (c *Client) metainfoPath(hash metainfo.Hash) string {
	return filepath.Join(c.metainfoDir, hash.HexString()+".torrent")
}

// saveMetainfo keeps the metadata, so that a restart does not depend on peers.
func (c *Client) saveMetainfo(t *torrent.Torrent) {
	mi := t.Metainfo()
	path := c.metainfoPath(t.InfoHash())
	if saved, err := metainfo.LoadFromFile(path); err == nil && saved.HashInfoBytes() == mi.HashInfoBytes() {
		return
	}
	err := os.MkdirAll(c.metainfoDir, 0o700)
	if err == nil {
		var data bytes.Buffer
		if err = mi.Write(&data); err == nil {
			if err = os.WriteFile(path+".tmp", data.Bytes(), 0o600); err == nil {
				err = os.Rename(path+".tmp", path)
			}
		}
	}
	if err != nil {
		log.Printf("[client] cannot save metadata of %s: %v", t.Name(), err)
	}
}

// startNew starts downloading a torrent, unless its files are already there.
// Then errUnread is returned, and the torrent waits for a recheck.
func (c *Client) startNew(t *torrent.Torrent) error {
	c.saveMetainfo(t)
	if c.findFiles(t.Info()) {
		c.mu.Lock()
		c.unread[t.InfoHash().String()] = true
		c.mu.Unlock()
		return errUnread
	}
	t.DownloadAll()
	return nil
}

// errUnread means there are files of the torrent that nobody has checked yet.
var errUnread = errors.New("the files have to be checked first")

// needsRecheck reports whether an added torrent goes on only after a recheck.
func needsRecheck(err error) bool {
	return errors.Is(err, errNoMetadata) || errors.Is(err, errUnread)
}

// AddMagnet adds a torrent from a magnet link and starts downloading. If the
// error needsRecheck, the torrent is in the client and the infohash is valid.
func (c *Client) AddMagnet(magnet string) (infoHash string, err error) {
	t, isNew, err := c.addMagnet(magnet)
	if err != nil {
		return "", err
	}

	select {
	case <-t.GotInfo():
	case <-time.After(metadataPatience):
		return t.InfoHash().String(), errNoMetadata
	}
	if isNew {
		err = c.startNew(t)
	}
	return t.InfoHash().String(), err
}

// AddFile adds a torrent from a .torrent file path and starts downloading. See
// AddMagnet about errors.
func (c *Client) AddFile(path string) (infoHash string, err error) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		return "", err
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return "", err
	}
	t, isNew, err := c.tClient.AddTorrentSpec(spec)
	if err != nil {
		return "", err
	}
	if isNew {
		err = c.startNew(t)
	}
	return t.InfoHash().String(), err
}

// StartSeeding re-enables download+upload for a torrent that's still in the
// client (paused via Stop). If the torrent was dropped (e.g. after a restart),
// it's re-added by magnet — in that case anacrolix re-checks existing data.
func (c *Client) StartSeeding(magnet string) (infoHash string, err error) {
	// Re-adding a torrent that's already in the client is a no-op in anacrolix,
	// and returns the existing *Torrent. We then just re-enable data flow.
	t, _, err := c.addMagnet(magnet)
	if err != nil {
		return "", err
	}
	select {
	case <-t.GotInfo():
	case <-time.After(metadataPatience):
		return "", errNoMetadata
	}
	c.mu.Lock()
	checking := c.checking[t.InfoHash().String()]
	c.mu.Unlock()
	if checking {
		return "", fmt.Errorf("torrent %s is being checked", t.InfoHash())
	}
	t.AllowDataDownload()
	t.AllowDataUpload()
	t.DownloadAll()
	c.mu.Lock()
	delete(c.paused, t.InfoHash().String())
	c.mu.Unlock()
	return t.InfoHash().String(), nil
}

// StopSeeding pauses a torrent's download and upload WITHOUT dropping it from
// the client, so piece-completion state is preserved and resume is instant.
func (c *Client) StopSeeding(infoHash string) error {
	hash, err := parseHash(infoHash)
	if err != nil {
		return err
	}
	t, ok := c.tClient.Torrent(hash)
	if !ok {
		return nil // not in client — nothing to pause
	}
	t.DisallowDataDownload()
	t.DisallowDataUpload()
	c.mu.Lock()
	c.paused[infoHash] = true
	c.mu.Unlock()
	return nil
}

// dropTorrent fully removes a torrent from the client. Used only on Delete.
func (c *Client) dropTorrent(infoHash string) {
	hash, err := parseHash(infoHash)
	if err != nil {
		return
	}
	if t, ok := c.tClient.Torrent(hash); ok {
		t.Drop()
	}
	if err := os.Remove(c.metainfoPath(hash)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[client] cannot remove saved metadata of %s: %v", infoHash, err)
	}
	c.mu.Lock()
	delete(c.paused, infoHash)
	delete(c.checking, infoHash)
	delete(c.unread, infoHash)
	c.mu.Unlock()
}

// isPaused reports whether a torrent was paused via StopSeeding.
// MUST be called with c.mu already held (Statuses uses it inside its lock).
func (c *Client) isPaused(infoHash string) bool {
	return c.paused[infoHash]
}

// recheck verifies local data piece by piece against its hashes, except for the
// files that still look the way they do in known. It returns the files that are
// right. The torrent remains paused when this returns; the service decides
// whether it should resume based on the latest persisted user preference.
//
// It waits for the metadata as long as ctx allows: a torrent without peers is
// not an error. Then waitTurn is called with the number of pieces to read.
func (c *Client) recheck(
	ctx context.Context,
	expectedInfoHash, magnet string,
	known []checkedFile,
	waitTurn func(pieces int) error,
) ([]checkedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec, err := c.magnetSpec(magnet)
	if err != nil {
		return nil, err
	}
	// Otherwise the library reads unfinished files on its own, besides the check
	// below and without waiting for its turn.
	spec.DisableInitialPieceCheck = true
	t, _, err := c.tClient.AddTorrentSpec(spec)
	if err != nil {
		return nil, err
	}
	infoHash := t.InfoHash().String()
	if infoHash != expectedInfoHash {
		return nil, fmt.Errorf("magnet infohash %s does not match stored infohash %s", infoHash, expectedInfoHash)
	}

	c.mu.Lock()
	if c.checking[infoHash] {
		c.mu.Unlock()
		return nil, fmt.Errorf("torrent %s is already being checked", infoHash)
	}
	c.checking[infoHash] = true
	c.paused[infoHash] = true
	delete(c.samples, infoHash)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.checking, infoHash)
		if errors.Is(ctx.Err(), context.Canceled) {
			delete(c.paused, infoHash)
		} else {
			c.paused[infoHash] = true
		}
		c.mu.Unlock()
	}()

	// Hashing data while peers are writing it can produce false negatives.
	t.DisallowDataDownload()
	t.DisallowDataUpload()

	select {
	case <-t.GotInfo():
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.saveMetainfo(t)

	unchanged := c.unchangedPieces(t.Info(), known)
	var pieces []int
	for i := range t.NumPieces() {
		if !unchanged[i] || !t.PieceState(i).Complete {
			pieces = append(pieces, i)
		}
	}
	if err := waitTurn(len(pieces)); err != nil {
		return nil, err
	}
	// Remember the files as they were before reading: a file changed meanwhile
	// will look different next time.
	before := c.lookAtFiles(t.Info())
	for _, i := range pieces {
		if err := t.Piece(i).VerifyDataContext(ctx); err != nil {
			return nil, fmt.Errorf("verifying piece %d: %w", i, err)
		}
	}
	c.mu.Lock()
	delete(c.unread, infoHash)
	c.mu.Unlock()
	return completeFiles(t, before), nil
}

// DeleteFiles removes the torrent's downloaded data from disk.
func (c *Client) DeleteFiles(name string) {
	if name == "" {
		return
	}
	// Torrents download into baseDir/<name> (or baseDir/<file> for single-file torrents).
	target := filepath.Join(c.baseDir, name)
	if !isWithinBase(c.baseDir, target) {
		log.Printf("[client] refusing to delete path outside base dir: %s", target)
		return
	}
	// An unfinished single-file torrent lives in "<name>.part".
	for _, path := range []string{target, target + ".part"} {
		if err := os.RemoveAll(path); err != nil {
			log.Printf("[client] error removing %s: %v", path, err)
		}
	}
}

// sampleSpeeds records a new speed sample for every active torrent.
// Call this ONCE per second from the broadcaster tick so the EMA window
// advances at a steady rate. Statuses() only reads the smoothed values.
func (c *Client) sampleSpeeds() {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.tClient.Torrents() {
		infoHash := t.InfoHash().String()
		tracker, ok := c.samples[infoHash]
		if !ok {
			tracker = newSpeedTracker()
			c.samples[infoHash] = tracker
		}
		stats := t.Stats()
		tracker.record(
			stats.BytesReadUsefulData.Int64(),
			stats.BytesWrittenData.Int64(),
			now,
		)
	}
}

// Statuses builds the current TorrentStatus for every active torrent.
// It only reads the last smoothed speeds (no sampling) so it can be called
// any number of times without distorting the values.
func (c *Client) Statuses() []TorrentStatus {
	c.mu.Lock()
	defer c.mu.Unlock()

	var out []TorrentStatus
	for _, t := range c.tClient.Torrents() {
		info := t.Info()
		infoHash := t.InfoHash().String()
		name := t.Name()

		// info may be nil if metadata isn't available yet.
		var size int64
		if info != nil {
			size = info.TotalLength()
		}

		completed := t.BytesCompleted()
		downloaded := completed

		// Read the last smoothed speed (already updated by sampleSpeeds in tick).
		var dlSpeed, ulSpeed int64
		if tracker, ok := c.samples[infoHash]; ok {
			dlSpeed, ulSpeed = tracker.current()
		}

		var progress float64
		if size > 0 {
			progress = clamp01(float64(completed) / float64(size))
		}

		// anacrolix exposes the count of connected seeders directly. Every other
		// connected peer is a leecher (or has not sent its bitfield yet), which is
		// the useful number for showing whether there is somebody to upload from.
		peerStats := t.Stats()
		seeders := peerStats.ConnectedSeeders
		leechers := peerStats.ActivePeers - seeders
		if leechers < 0 {
			leechers = 0
		}

		status := StatusDownloading
		if info == nil {
			status = StatusMetadata
		} else if completed >= size && size > 0 {
			status = StatusSeeding
		}
		// A paused torrent stays in the client but shouldn't show as active.
		if c.isPaused(infoHash) {
			status = StatusPaused
		}
		if c.checking[infoHash] || c.unread[infoHash] {
			status = StatusChecking
		}

		// ETA: seconds remaining, based on the smoothed speed.
		var eta int64
		if status == StatusDownloading && dlSpeed > 0 && size > completed {
			eta = (size - completed) / dlSpeed
		}

		out = append(out, TorrentStatus{
			ID:            infoHash,
			InfoHash:      infoHash,
			Name:          name,
			Status:        status,
			Progress:      progress,
			DownloadSpeed: dlSpeed,
			UploadSpeed:   ulSpeed,
			Seeders:       seeders,
			Leechers:      leechers,
			Eta:           eta,
			Size:          size,
			Downloaded:    downloaded,
		})
	}
	return out
}

// Files returns the file list for a torrent (requires metadata).
func (c *Client) Files(infoHash string) ([]FileInfo, error) {
	hash, err := parseHash(infoHash)
	if err != nil {
		return nil, err
	}
	t, ok := c.tClient.Torrent(hash)
	if !ok {
		return nil, fmt.Errorf("torrent with infohash %s not found in client", infoHash)
	}
	// t.Files() panics while the magnet is still waiting for metadata.
	if t.Info() == nil {
		return nil, fmt.Errorf("metadata not available yet for %s", infoHash)
	}
	var files []FileInfo
	for _, f := range t.Files() {
		files = append(files, FileInfo{
			Path: f.DisplayPath(),
			Size: f.Length(),
		})
	}
	return files, nil
}

// torrentName returns the display name of an active torrent ("" if not active).
func (c *Client) torrentName(infoHash string) string {
	hash, err := parseHash(infoHash)
	if err != nil {
		return ""
	}
	t, ok := c.tClient.Torrent(hash)
	if !ok {
		return ""
	}
	return t.Name()
}

// torrentSize returns the total size of an active torrent (0 if metadata absent).
func (c *Client) torrentSize(infoHash string) int64 {
	hash, err := parseHash(infoHash)
	if err != nil {
		return 0
	}
	t, ok := c.tClient.Torrent(hash)
	if !ok {
		return 0
	}
	info := t.Info()
	if info == nil {
		return 0
	}
	return info.TotalLength()
}

// MagnetFor returns the magnet link of an active torrent.
func (c *Client) MagnetFor(infoHash string) (string, error) {
	hash, err := parseHash(infoHash)
	if err != nil {
		return "", err
	}
	t, ok := c.tClient.Torrent(hash)
	if !ok {
		return "", fmt.Errorf("torrent with infohash %s not found", infoHash)
	}
	mi := t.Metainfo()
	m, err := mi.MagnetV2()
	if err != nil {
		return "", err
	}
	return m.String(), nil
}

// Close gracefully shuts down the torrent client.
func (c *Client) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	go func() {
		<-ctx.Done()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			log.Println("[torrent] FORCE shutdown (timeout)")
			os.Exit(1)
		}
	}()

	log.Println("[torrent] Initiating graceful shutdown...")
	c.tClient.Close()
	log.Println("[torrent] Shutdown completed")
	return nil
}

// isWithinBase ensures target resolves inside baseDir (path-traversal guard for deletion).
func isWithinBase(baseDir, target string) bool {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	return strings.HasPrefix(absTarget, absBase+string(filepath.Separator))
}

// MagnetFromFile derives a magnet URI from a .torrent file on disk.
func MagnetFromFile(path string) (string, error) {
	mi, err := metainfo.LoadFromFile(path)
	if err != nil {
		return "", err
	}
	m, err := mi.MagnetV2()
	if err != nil {
		return "", err
	}
	return m.String(), nil
}
