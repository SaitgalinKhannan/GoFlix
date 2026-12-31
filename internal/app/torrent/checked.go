package torrent

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// checkedFile is a file with the right contents and how it looked at that time.
type checkedFile struct {
	Path    string    `json:"path"` // inside the download folder
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// filePath tells where a file of a torrent is, inside the download folder.
func filePath(info *metainfo.Info, file metainfo.FileInfo) string {
	return filepath.Join(append([]string{info.BestName()}, file.BestPath()...)...)
}

// onDisk reports whether the file exists at all: padding is never stored.
func onDisk(file metainfo.FileInfo) bool {
	return file.Length > 0 && !strings.Contains(file.Attr, "p")
}

// unchangedPieces tells which pieces need no reading, because every file they
// belong to still looks the way it does in known.
func (c *Client) unchangedPieces(info *metainfo.Info, known []checkedFile) []bool {
	same := make(map[string]bool, len(known))
	for _, file := range known {
		stat, err := os.Stat(filepath.Join(c.baseDir, file.Path))
		same[file.Path] = err == nil && stat.Mode().IsRegular() &&
			stat.Size() == file.Size && stat.ModTime().Equal(file.ModTime)
	}

	unchanged := make([]bool, info.NumPieces())
	for i := range unchanged {
		unchanged[i] = len(known) > 0
	}
	for _, file := range info.UpvertedFiles() {
		if !onDisk(file) || same[filePath(info, file)] {
			continue
		}
		for i := file.BeginPieceIndex(info.PieceLength); i < file.EndPieceIndex(info.PieceLength); i++ {
			unchanged[i] = false
		}
	}
	return unchanged
}

// findFiles reports whether files of a torrent are there before it downloads
// anything. The library takes such files for complete by their names alone.
func (c *Client) findFiles(info *metainfo.Info) bool {
	for _, file := range info.UpvertedFiles() {
		if onDisk(file) {
			if _, err := os.Stat(filepath.Join(c.baseDir, filePath(info, file))); err == nil {
				return true
			}
		}
	}
	return false
}

// lookAtFiles tells how the files of a torrent look now. Files still being
// downloaded have another name and are left out.
func (c *Client) lookAtFiles(info *metainfo.Info) map[string]checkedFile {
	files := make(map[string]checkedFile)
	for _, file := range info.UpvertedFiles() {
		path := filePath(info, file)
		if !onDisk(file) {
			continue
		}
		if stat, err := syncedStat(filepath.Join(c.baseDir, path)); err == nil && stat.Size() == file.Length {
			files[path] = checkedFile{Path: path, Size: stat.Size(), ModTime: stat.ModTime()}
		}
	}
	return files
}

// syncedStat waits until the file is on the disk. Otherwise a power cut could
// leave a file that looks right but has lost its last data.
func syncedStat(path string) (os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := file.Sync(); err != nil {
		return nil, err
	}
	return file.Stat()
}

// completeFiles keeps the files whose every piece is right.
func completeFiles(t *torrent.Torrent, looks map[string]checkedFile) []checkedFile {
	var checked []checkedFile
	for _, file := range t.Files() {
		look, ok := looks[filePath(t.Info(), file.FileInfo())]
		if ok && file.BytesCompleted() == file.Length() {
			checked = append(checked, look)
		}
	}
	return checked
}

// downloadedFiles returns the files of a torrent that has just been downloaded:
// every piece was checked on arrival. Files found on the disk do not count.
func (c *Client) downloadedFiles(infoHash string) []checkedFile {
	hash, err := parseHash(infoHash)
	if err != nil {
		return nil
	}
	c.mu.Lock()
	unread := c.unread[infoHash]
	c.mu.Unlock()
	t, ok := c.tClient.Torrent(hash)
	if unread || !ok || t.Info() == nil {
		return nil
	}
	return completeFiles(t, c.lookAtFiles(t.Info()))
}
