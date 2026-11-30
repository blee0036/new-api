// Package trafficaudit writes the traffic audit files: one JSON line per relay
// request with the client request, every upstream call and the client
// response in full, in hourly files under the server log directory. Files of
// past hours are compressed with gzip and removed after the retention period.
package trafficaudit

import (
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	// DirName is the folder in the server log directory that holds the files.
	DirName = "traffic-audit"

	filePrefix     = "traffic-audit-"
	hourLayout     = "2006010215"
	plainExt       = ".jsonl"
	compressingExt = ".jsonl.compressing"
	gzipExt        = ".jsonl.gz"
	maintainEvery  = time.Minute
)

var errWriterClosed = errors.New("traffic audit writer is closed")

// Writer appends records to the file of the current hour and compresses the
// files of past hours. A file is named
// traffic-audit-<node>-<YYYYMMDDHH>.jsonl, in the server's local time.
type Writer struct {
	dir           string
	ownPrefix     string
	now           func() time.Time
	retentionDays func() int

	mu         sync.Mutex
	file       *os.File
	hour       string
	prunedHour string
	closed     bool

	stop chan struct{}
	done chan struct{}
}

// NewWriter returns a writer for dir. node names this process's files so
// that nodes sharing a log directory never write or compress each other's.
func NewWriter(dir, node string, now func() time.Time, retentionDays func() int) *Writer {
	return &Writer{
		dir:           dir,
		ownPrefix:     filePrefix + fileSafeNode(node) + "-",
		now:           now,
		retentionDays: retentionDays,
	}
}

func fileSafeNode(node string) string {
	safe := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, node)
	if safe == "" {
		return "node"
	}
	return safe
}

// Write appends one record line to the file of the current hour.
func (w *Writer) Write(line []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errWriterClosed
	}
	hour := w.now().Format(hourLayout)
	if w.file == nil || w.hour != hour {
		w.closeFileLocked()
		if err := os.MkdirAll(w.dir, 0o700); err != nil {
			return err
		}
		file, err := os.OpenFile(filepath.Join(w.dir, w.ownPrefix+hour+plainExt), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		w.file, w.hour = file, hour
	}
	if _, err := w.file.Write(line); err != nil {
		return err
	}
	_, err := w.file.Write([]byte{'\n'})
	return err
}

func (w *Writer) closeFileLocked() {
	if w.file == nil {
		return
	}
	if err := w.file.Close(); err != nil {
		common.SysError(common.LogText("traffic audit write failed: %s", err.Error()))
	}
	w.file, w.hour = nil, ""
}

// Maintain closes the file of a past hour, compresses this node's finished
// files, including those an earlier process left behind, and once an hour
// removes compressed files older than the retention period.
func (w *Writer) Maintain() {
	now := w.now()
	current := now.Format(hourLayout)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.hour != current {
		w.closeFileLocked()
	}
	claimed := w.claimFinishedLocked(current)
	prune := w.prunedHour != current
	w.prunedHour = current
	w.mu.Unlock()

	for _, path := range claimed {
		if err := compressFile(path); err != nil {
			common.SysError(common.LogText("traffic audit compression failed: %s", err.Error()))
		}
	}
	if prune {
		w.prune(now)
	}
}

// claimFinishedLocked renames this node's plain files of hours other than the
// current one to .compressing, so that a later write to the same hour starts
// a new file instead of growing one being compressed. It returns every
// .compressing file, including those a stopped process left.
func (w *Writer) claimFinishedLocked(current string) []string {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			common.SysError(common.LogText("traffic audit compression failed: %s", err.Error()))
		}
		return nil
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	var claimed []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, w.ownPrefix) {
			continue
		}
		if _, ok := w.ownHour(name, compressingExt); ok {
			claimed = append(claimed, filepath.Join(w.dir, name))
			continue
		}
		hour, ok := w.ownHour(name, plainExt)
		if !ok || hour == current || names[strings.TrimSuffix(name, plainExt)+compressingExt] {
			continue
		}
		target := filepath.Join(w.dir, strings.TrimSuffix(name, plainExt)+compressingExt)
		if err := os.Rename(filepath.Join(w.dir, name), target); err != nil {
			common.SysError(common.LogText("traffic audit compression failed: %s", err.Error()))
			continue
		}
		claimed = append(claimed, target)
	}
	return claimed
}

// ownHour returns the hour of a file this node wrote with extension ext. The
// hour must be exactly YYYYMMDDHH, so a node whose name extends this node's
// name is not mistaken for it.
func (w *Writer) ownHour(name, ext string) (string, bool) {
	rest, ok := strings.CutPrefix(name, w.ownPrefix)
	if !ok {
		return "", false
	}
	hour, ok := strings.CutSuffix(rest, ext)
	if !ok || len(hour) != len(hourLayout) {
		return "", false
	}
	if _, err := time.Parse(hourLayout, hour); err != nil {
		return "", false
	}
	return hour, true
}

// compressFile gzips a .compressing file into the .jsonl.gz of its hour and
// removes it. When that .jsonl.gz already exists (the hour was written again,
// as when the clock goes back), the data is appended as another gzip member;
// gzip readers read concatenated members as one stream.
func compressFile(src string) error {
	dst := strings.TrimSuffix(src, compressingExt) + gzipExt
	if _, err := os.Stat(dst); err == nil {
		file, err := os.OpenFile(dst, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if err := gzipInto(file, src); err != nil {
			_ = file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		return os.Remove(src)
	}
	tmp := dst + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := gzipInto(file, src); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

func gzipInto(file *os.File, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	zw := gzip.NewWriter(file)
	if _, err := io.Copy(zw, in); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return file.Sync()
}

// prune removes compressed files, of any node, whose hour ended before the
// retention period. A retention of 0 days keeps every file.
func (w *Writer) prune(now time.Time) {
	days := w.retentionDays()
	if days <= 0 {
		return
	}
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			common.SysError(common.LogText("traffic audit cleanup failed: %s", err.Error()))
		}
		return
	}
	cutoff := now.AddDate(0, 0, -days)
	for _, entry := range entries {
		name := entry.Name()
		stem, ok := strings.CutSuffix(name, gzipExt)
		if entry.IsDir() || !ok || !strings.HasPrefix(name, filePrefix) || len(stem) < len(hourLayout) {
			continue
		}
		hour, err := time.ParseInLocation(hourLayout, stem[len(stem)-len(hourLayout):], now.Location())
		if err != nil || hour.Add(time.Hour).After(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(w.dir, name)); err != nil {
			common.SysError(common.LogText("traffic audit cleanup failed: %s", err.Error()))
		}
	}
}

// start runs Maintain now and then every minute until Close.
func (w *Writer) start() {
	w.stop = make(chan struct{})
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		ticker := time.NewTicker(maintainEvery)
		defer ticker.Stop()
		w.Maintain()
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
				w.Maintain()
			}
		}
	}()
}

// Close stops maintenance and closes the current file. The file of the
// current hour is compressed by the next process once its hour has passed.
func (w *Writer) Close() {
	if w.stop != nil {
		close(w.stop)
		<-w.done
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closeFileLocked()
	w.closed = true
}

var activeWriter atomic.Pointer[Writer]

// Start opens the traffic audit writer in the server log directory and starts
// its maintenance. Without a log directory there is nothing to write to and
// the audit stays off.
func Start() {
	if *common.LogDir == "" {
		return
	}
	w := NewWriter(filepath.Join(*common.LogDir, DirName), common.NodeName, time.Now, operation_setting.TrafficAuditRetentionDays)
	w.start()
	if previous := activeWriter.Swap(w); previous != nil {
		previous.Close()
	}
}

// Close stops the writer Start opened. Requests that finish afterwards are
// not written.
func Close() {
	if w := activeWriter.Swap(nil); w != nil {
		w.Close()
	}
}
