package torrent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"
)

// Service coordinates the torrent client, persistent state, the concurrent-download
// scheduler, and SSE status broadcasting.
type Service struct {
	client        *Client
	state         *StateManager
	hub           *StatusHub
	maxConcurrent int

	// Rechecks are serialized because hashing several large torrents in parallel
	// turns a useful integrity check into avoidable disk contention.
	recheckMu    sync.RWMutex
	rechecks     map[string]*recheckJob
	recheckSlots chan struct{}
}

type recheckJob struct {
	err     string
	waiting bool // nobody has told yet what is inside the torrent
	cancel  context.CancelFunc
}

// NewService creates a new torrent service.
func NewService(client *Client, sm *StateManager, hub *StatusHub, maxConcurrent int) *Service {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &Service{
		client:        client,
		state:         sm,
		hub:           hub,
		maxConcurrent: maxConcurrent,
		rechecks:      make(map[string]*recheckJob),
		recheckSlots:  make(chan struct{}, 1),
	}
}

// AddMagnet adds a torrent from a magnet link.
func (s *Service) AddMagnet(magnet string) (*TorrentStatus, error) {
	infoHash, err := s.client.AddMagnet(magnet)
	return s.added(infoHash, magnet, err)
}

// AddFile adds a torrent from a .torrent file path.
func (s *Service) AddFile(path, magnet string) (*TorrentStatus, error) {
	infoHash, err := s.client.AddFile(path)
	return s.added(infoHash, magnet, err)
}

// added remembers a torrent that the client has just taken. The download starts
// after a check when the client asks for one.
func (s *Service) added(infoHash, magnet string, err error) (*TorrentStatus, error) {
	if err != nil && !needsRecheck(err) {
		return nil, err
	}
	name := s.client.torrentName(infoHash)
	s.state.Add(&storedTorrent{
		InfoHash: infoHash,
		Name:     name,
		Magnet:   magnet,
		Size:     s.client.torrentSize(infoHash),
		AddedAt:  time.Now(),
		Seeding:  true,
	})
	if st, ok := s.state.Get(infoHash); ok && err != nil {
		if err := s.enqueueRecheck(*st, nil); err != nil {
			log.Printf("Already checking %s: %v", name, err)
		}
	}
	s.publish()
	return s.statusOf(infoHash), nil
}

// List returns the merged status of all known torrents (active + stored).
func (s *Service) List() []TorrentStatus {
	active := s.client.Statuses()
	activeMap := make(map[string]TorrentStatus, len(active))
	for _, a := range active {
		activeMap[a.InfoHash] = a
	}

	stored := s.state.All()
	out := make([]TorrentStatus, 0, len(stored))
	for _, st := range stored {
		if a, ok := activeMap[st.InfoHash]; ok {
			// merge stored metadata + completion into the live status
			a.Name = orDefault(a.Name, st.Name)
			a.Size = orSize(a.Size, st.Size)
			a.AddedAt = st.AddedAt
			a.CompletedAt = st.CompletedAt
			s.applyRecheckStatus(&a)
			out = append(out, a)
		} else {
			// not active in client → reflect stored/paused state
			status := StatusPaused
			var progress float64
			var downloaded int64
			if st.CompletedAt != nil {
				status = StatusCompleted
				progress = 1
				downloaded = st.Size
			}
			item := TorrentStatus{
				ID:          st.InfoHash,
				InfoHash:    st.InfoHash,
				Name:        st.Name,
				Status:      status,
				Progress:    progress,
				Size:        st.Size,
				Downloaded:  downloaded,
				AddedAt:     st.AddedAt,
				CompletedAt: st.CompletedAt,
			}
			s.applyRecheckStatus(&item)
			out = append(out, item)
		}
	}

	// Include active torrents that aren't yet persisted (rare race).
	for _, a := range active {
		if _, ok := activeMap2(out, a.InfoHash); !ok {
			out = append(out, a)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].AddedAt.After(out[j].AddedAt)
	})
	return out
}

// Get returns a single torrent's status, including its files.
func (s *Service) Get(infoHash string) (*TorrentStatus, error) {
	status := s.statusOf(infoHash)
	if status == nil {
		return nil, fmt.Errorf("torrent with infohash %s not found", infoHash)
	}
	if files, err := s.client.Files(infoHash); err == nil {
		status.Files = files
	}
	return status, nil
}

// Delete removes a torrent. If deleteFiles is true, downloaded files are removed from disk.
func (s *Service) Delete(infoHash string, deleteFiles bool) error {
	st, ok := s.state.Get(infoHash)

	s.cancelRecheck(infoHash)
	// Fully drop the torrent from the client (not just pause).
	s.client.dropTorrent(infoHash)
	// Without the metadata nothing has been downloaded, and the name comes from
	// the magnet link: it may match the folder of another film.
	if deleteFiles && ok && st.Size > 0 {
		s.client.DeleteFiles(st.Name)
	}
	s.state.Remove(infoHash)
	s.publish()
	return nil
}

// StartSeeding re-activates a paused torrent (keeps its data).
func (s *Service) StartSeeding(infoHash string) error {
	st, ok := s.state.Get(infoHash)
	if !ok {
		return fmt.Errorf("torrent with infohash %s not found", infoHash)
	}
	if st.Magnet == "" {
		return fmt.Errorf("no magnet link stored for torrent %s", infoHash)
	}
	// A running recheck owns the torrent's data flow. Record the desired state
	// now and let runRecheck resume it after the last piece has been verified.
	if recheckErr, exists := s.recheckState(infoHash); exists {
		s.state.SetSeeding(infoHash, true)
		if recheckErr != "" {
			return s.enqueueRecheck(*st, nil)
		}
		s.publish()
		return nil
	}
	if _, err := s.client.StartSeeding(st.Magnet); err != nil {
		s.state.SetSeeding(infoHash, false)
		return fmt.Errorf("failed to start seeding: %w", err)
	}
	s.state.SetSeeding(infoHash, true)
	s.publish()
	return nil
}

// StopSeeding stops a torrent (drops it from the client, files preserved).
func (s *Service) StopSeeding(infoHash string) error {
	if !s.state.SetSeeding(infoHash, false) {
		return fmt.Errorf("torrent with infohash %s not found", infoHash)
	}
	if err := s.client.StopSeeding(infoHash); err != nil {
		return err
	}
	s.publish()
	return nil
}

// Recheck queues a full hash verification of a torrent's existing data, like
// "Force Recheck" in qBittorrent.
func (s *Service) Recheck(infoHash string) error {
	st, ok := s.state.Get(infoHash)
	if !ok {
		return fmt.Errorf("torrent with infohash %s not found", infoHash)
	}
	if st.Magnet == "" {
		return fmt.Errorf("no magnet link stored for torrent %s", infoHash)
	}
	return s.enqueueRecheck(*st, nil)
}

// SpeedLimits returns global download and upload limits in bytes per second.
func (s *Service) SpeedLimits() SpeedLimits {
	return s.client.SpeedLimits()
}

// SetSpeedLimits applies and persists global download and upload limits.
func (s *Service) SetSpeedLimits(limits SpeedLimits) error {
	return s.client.SetSpeedLimits(limits)
}

// StartBackgroundWorkers runs the status broadcaster, the concurrent-download
// scheduler, and the completion monitor. All stop when ctx is done.
func (s *Service) StartBackgroundWorkers(ctx context.Context) {
	// Check persisted torrents before trusting their completion state.
	s.resumeOnStartup()

	// Broadcaster: builds statuses every second, marks completions, pushes to SSE hub.
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.tick()
			case <-ctx.Done():
				log.Println("Stopping torrent monitor...")
				return
			}
		}
	}()

	// Scheduler: enforces the concurrent active-download limit.
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.enforceLimit()
			case <-ctx.Done():
				log.Println("Stopping scheduler...")
				return
			}
		}
	}()
}

// resumeOnStartup schedules a check of every persisted torrent that reads only
// the files changed since they were last known to be right. Active torrents
// resume only after it; user-paused torrents stay paused.
func (s *Service) resumeOnStartup() {
	for _, st := range s.state.All() {
		if st.Magnet == "" {
			log.Printf("Cannot recheck %s on startup: no magnet link stored", st.Name)
			continue
		}
		if err := s.enqueueRecheck(st, st.Checked); err != nil {
			log.Printf("Failed to queue startup recheck for %s: %v", st.Name, err)
		}
	}
}

// enqueueRecheck starts a check in the background. Files that still look the way
// they do in known are not read.
func (s *Service) enqueueRecheck(st storedTorrent, known []checkedFile) error {
	s.recheckMu.Lock()
	if job, ok := s.rechecks[st.InfoHash]; ok && job.err == "" {
		s.recheckMu.Unlock()
		return fmt.Errorf("torrent %s is already queued for recheck", st.InfoHash)
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &recheckJob{cancel: cancel, waiting: true}
	s.rechecks[st.InfoHash] = job
	s.recheckMu.Unlock()

	s.publish()
	go s.runRecheck(ctx, st, known, job)
	return nil
}

func (s *Service) runRecheck(ctx context.Context, st storedTorrent, known []checkedFile, job *recheckJob) {
	// Torrents wait for their metadata side by side and read the disk in turn.
	reading := false
	defer func() {
		if reading {
			<-s.recheckSlots
		}
	}()
	checked, err := s.client.recheck(ctx, st.InfoHash, st.Magnet, known, func(pieces int) error {
		s.recheckMu.Lock()
		job.waiting = false
		s.recheckMu.Unlock()
		if pieces == 0 {
			log.Printf("Files have not changed: %s", st.Name)
			return nil
		}
		select {
		case s.recheckSlots <- struct{}{}:
			reading = true
		case <-ctx.Done():
			return ctx.Err()
		}
		log.Printf("Rechecking torrent data: %s, %d pieces", st.Name, pieces)
		return nil
	})
	if err == nil {
		s.state.SetChecked(st.InfoHash, checked)
		s.state.SetInfo(st.InfoHash, s.client.torrentName(st.InfoHash), s.client.torrentSize(st.InfoHash))
		if status := s.statusOf(st.InfoHash); status != nil && status.Progress >= 1 {
			s.state.MarkCompleted(st.InfoHash)
		} else {
			s.state.MarkIncomplete(st.InfoHash)
		}

		// Read the preference again: the user may have pressed Stop while the
		// recheck was running.
		if current, ok := s.state.Get(st.InfoHash); ok && current.Seeding {
			if _, resumeErr := s.client.StartSeeding(current.Magnet); resumeErr != nil {
				err = fmt.Errorf("resume after recheck: %w", resumeErr)
			}
		}
	}

	s.recheckMu.Lock()
	// The job may have been canceled and removed while waiting for disk access.
	if current := s.rechecks[st.InfoHash]; current != job {
		s.recheckMu.Unlock()
		return
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		job.err = err.Error()
		job.cancel = nil
	} else {
		delete(s.rechecks, st.InfoHash)
	}
	s.recheckMu.Unlock()

	if err != nil {
		log.Printf("Failed to recheck torrent %s: %v", st.Name, err)
	} else {
		log.Printf("Finished rechecking torrent data: %s", st.Name)
	}
	s.publish()
}

func (s *Service) applyRecheckStatus(status *TorrentStatus) {
	s.recheckMu.RLock()
	job, ok := s.rechecks[status.InfoHash]
	var recheckErr string
	var waiting bool
	if ok {
		recheckErr, waiting = job.err, job.waiting
	}
	s.recheckMu.RUnlock()
	if !ok {
		return
	}
	if recheckErr != "" {
		status.Status = StatusError
		status.Error = "recheck failed: " + recheckErr
		return
	}
	status.Status = StatusChecking
	status.DownloadSpeed = 0
	status.UploadSpeed = 0
	status.Eta = 0
	if !waiting {
		return
	}
	// The files cannot be checked yet, so tell what is known about them.
	status.Status = StatusMetadata
	if status.CompletedAt != nil {
		status.Status = StatusCompleted
		status.Progress = 1
		status.Downloaded = status.Size
	} else if st, ok := s.state.Get(status.InfoHash); ok && !st.Seeding {
		status.Status = StatusPaused
	}
}

func (s *Service) recheckState(infoHash string) (string, bool) {
	s.recheckMu.RLock()
	job, ok := s.rechecks[infoHash]
	var recheckErr string
	if ok {
		recheckErr = job.err
	}
	s.recheckMu.RUnlock()
	return recheckErr, ok
}

func (s *Service) cancelRecheck(infoHash string) {
	s.recheckMu.Lock()
	job, ok := s.rechecks[infoHash]
	var cancel context.CancelFunc
	if ok {
		cancel = job.cancel
		delete(s.rechecks, infoHash)
	}
	s.recheckMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// tick samples speeds (advances the EMA window), marks newly completed
// torrents, and broadcasts. Called once per second.
func (s *Service) tick() {
	s.client.sampleSpeeds()
	for _, status := range s.client.Statuses() {
		if status.Status == StatusSeeding || status.Status == StatusCompleted {
			if s.state.MarkCompleted(status.InfoHash) {
				// Not here: a big film may take a while to reach the disk.
				go func(infoHash string) {
					s.state.SetChecked(infoHash, s.client.downloadedFiles(infoHash))
				}(status.InfoHash)
			}
		}
	}
	s.publish()
}

// enforceLimit pauses low-priority downloads beyond maxConcurrent and resumes
// paused ones when slots free up. Paused torrents stay in the client so their
// piece-completion is preserved for instant resume.
func (s *Service) enforceLimit() {
	active := s.client.Statuses()

	// Count torrents currently downloading (not paused, not completed).
	var downloading []TorrentStatus
	var pausedNotDone []TorrentStatus
	for _, a := range active {
		switch a.Status {
		case StatusDownloading, StatusMetadata:
			downloading = append(downloading, a)
		case StatusPaused:
			if a.Progress < 1 {
				pausedNotDone = append(pausedNotDone, a)
			}
		}
	}

	// If under the limit, resume paused torrents to fill slots.
	sort.Slice(pausedNotDone, func(i, j int) bool {
		return pausedNotDone[i].Progress > pausedNotDone[j].Progress // most-progressed first
	})
	for _, p := range pausedNotDone {
		if len(downloading) >= s.maxConcurrent {
			break
		}
		// Only resume torrents the scheduler itself paused; skip user-paused ones.
		if st, ok := s.state.Get(p.InfoHash); ok && !st.Seeding {
			continue
		}
		log.Printf("[scheduler] resuming torrent: %s", p.Name)
		if st, ok := s.state.Get(p.InfoHash); ok {
			if _, err := s.client.StartSeeding(st.Magnet); err == nil {
				downloading = append(downloading, p)
			}
		}
	}

	if len(downloading) <= s.maxConcurrent {
		return
	}
	// Pause the least-progressed downloads beyond the limit.
	sort.Slice(downloading, func(i, j int) bool {
		return downloading[i].Progress < downloading[j].Progress
	})
	for _, d := range downloading[s.maxConcurrent:] {
		log.Printf("[scheduler] pausing torrent to respect concurrent limit: %s", d.Name)
		if err := s.client.StopSeeding(d.InfoHash); err != nil {
			log.Printf("[scheduler] error stopping %s: %v", d.InfoHash, err)
		}
	}
}

// publish broadcasts current statuses to all SSE subscribers.
func (s *Service) publish() {
	if s.hub == nil {
		return
	}
	s.hub.Broadcast(s.List())
}

// Subscribe registers an SSE client and returns its receive channel and an
// initial snapshot. Call Unsubscribe when the client disconnects.
func (s *Service) Subscribe() (chan []byte, []byte) {
	if s.hub == nil {
		ch := make(chan []byte)
		return ch, nil
	}
	return s.hub.Subscribe()
}

// Unsubscribe removes an SSE client.
func (s *Service) Unsubscribe(ch chan []byte) {
	if s.hub == nil {
		return
	}
	s.hub.Unsubscribe(ch)
}

// statusOf returns the merged status for a single torrent, or nil if unknown.
func (s *Service) statusOf(infoHash string) *TorrentStatus {
	for _, status := range s.List() {
		if status.InfoHash == infoHash {
			s := status
			return &s
		}
	}
	return nil
}

// orDefault returns v if non-empty, else fallback.
func orDefault(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// orSize returns v if positive, else fallback.
func orSize(v, fallback int64) int64 {
	if v > 0 {
		return v
	}
	return fallback
}

// activeMap2 checks whether infoHash exists in the slice.
func activeMap2(statuses []TorrentStatus, infoHash string) (TorrentStatus, bool) {
	for _, s := range statuses {
		if s.InfoHash == infoHash {
			return s, true
		}
	}
	return TorrentStatus{}, false
}
