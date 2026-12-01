// Package trafficaudit writes the traffic audit files: one JSON line per relay
// request with the client request, every upstream call and the client
// response in full, in hourly files under the server log directory. A file
// that reaches the size limit is followed by another one of the same hour.
// Finished files are compressed with gzip and removed after the retention
// period, or oldest first when the folder grows past its size limit.
package trafficaudit

import (
	"cmp"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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

// fileNamePattern matches traffic-audit-<node>-<YYYYMMDDHH>[.<part>]<ext>.
var fileNamePattern = regexp.MustCompile(`^traffic-audit-(.+)-(\d{10})(?:\.(\d+))?(\.jsonl(?:\.compressing|\.gz)?)$`)

// auditFile is what the name of a traffic audit file tells.
type auditFile struct {
	node string
	hour string
	part int
	ext  string
}

func parseFileName(name string) (auditFile, bool) {
	match := fileNamePattern.FindStringSubmatch(name)
	if match == nil {
		return auditFile{}, false
	}
	if _, err := time.Parse(hourLayout, match[2]); err != nil {
		return auditFile{}, false
	}
	file := auditFile{node: match[1], hour: match[2], ext: match[4]}
	if match[3] != "" {
		part, err := strconv.Atoi(match[3])
		if err != nil {
			return auditFile{}, false
		}
		file.part = part
	}
	return file, true
}

// Writer appends records to the file of the current hour and compresses the
// finished files. The first file of an hour is named
// traffic-audit-<node>-<YYYYMMDDHH>.jsonl, in the server's local time; the
// files that follow it within the hour add .1, .2 and so on before .jsonl.
type Writer struct {
	dir    string
	node   string
	now    func() time.Time
	limits func() operation_setting.TrafficAuditLimits

	mu     sync.Mutex
	file   *os.File
	name   string
	hour   string
	size   int64
	closed bool

	stop chan struct{}
	done chan struct{}
}

// NewWriter returns a writer for dir. node names this process's files so
// that nodes sharing a log directory never write or compress each other's.
// limits is read on every use, so a changed setting applies at once.
func NewWriter(dir, node string, now func() time.Time, limits func() operation_setting.TrafficAuditLimits) *Writer {
	return &Writer{
		dir:    dir,
		node:   fileSafeNode(node),
		now:    now,
		limits: limits,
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

// Write appends one record line to the file of the current hour. It starts a
// new file first when the hour changed or the line would take the file past
// the size limit; a line larger than the limit gets a file of its own.
func (w *Writer) Write(line []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errWriterClosed
	}
	hour := w.now().Format(hourLayout)
	maxBytes := w.limits().MaxFileBytes
	full := maxBytes > 0 && w.size > 0 && w.size+int64(len(line))+1 > maxBytes
	if w.file != nil && (w.hour != hour || full) {
		w.closeFileLocked()
	}
	if w.file == nil {
		if err := w.openLocked(hour); err != nil {
			return err
		}
	}
	written, err := w.file.Write(line)
	w.size += int64(written)
	if err != nil {
		return err
	}
	written, err = w.file.Write([]byte{'\n'})
	w.size += int64(written)
	return err
}

// openLocked starts a new file for hour, numbered after every file this node
// already has for that hour, so that no file is written again once it was
// closed: Maintain may be compressing it.
func (w *Writer) openLocked(hour string) error {
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return err
	}
	part := 0
	for _, entry := range entries {
		file, ok := parseFileName(entry.Name())
		if ok && file.node == w.node && file.hour == hour {
			part = max(part, file.part+1)
		}
	}
	name := filePrefix + w.node + "-" + hour + plainExt
	if part > 0 {
		name = filePrefix + w.node + "-" + hour + "." + strconv.Itoa(part) + plainExt
	}
	file, err := os.OpenFile(filepath.Join(w.dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	w.file, w.name, w.hour, w.size = file, name, hour, 0
	return nil
}

func (w *Writer) closeFileLocked() {
	if w.file == nil {
		return
	}
	if err := w.file.Close(); err != nil {
		common.SysError(common.LogText("traffic audit write failed: %s", err.Error()))
	}
	w.file, w.name, w.hour, w.size = nil, "", "", 0
}

// Maintain closes the file of a past hour, compresses this node's finished
// files, including those an earlier process left behind, and removes the
// compressed files that are past the retention period or over the size limit
// of the folder.
func (w *Writer) Maintain() {
	now := w.now()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.hour != now.Format(hourLayout) {
		w.closeFileLocked()
	}
	claimed := w.claimFinishedLocked()
	w.mu.Unlock()

	for _, path := range claimed {
		if err := compressFile(path); err != nil {
			common.SysError(common.LogText("traffic audit compression failed: %s", err.Error()))
		}
	}
	w.prune(now)
}

// claimFinishedLocked renames this node's plain files, except the one being
// written, to .compressing, so that each is compressed once even if the next
// Maintain starts before compression ends. It returns every .compressing
// file, including those a stopped process left.
func (w *Writer) claimFinishedLocked() []string {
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
		file, ok := parseFileName(name)
		if entry.IsDir() || !ok || file.node != w.node {
			continue
		}
		if file.ext == compressingExt {
			claimed = append(claimed, filepath.Join(w.dir, name))
			continue
		}
		stem, plain := strings.CutSuffix(name, plainExt)
		if !plain || name == w.name || names[stem+compressingExt] {
			continue
		}
		target := filepath.Join(w.dir, stem+compressingExt)
		if err := os.Rename(filepath.Join(w.dir, name), target); err != nil {
			common.SysError(common.LogText("traffic audit compression failed: %s", err.Error()))
			continue
		}
		claimed = append(claimed, target)
	}
	return claimed
}

// compressFile gzips a .compressing file into the .jsonl.gz of the same name
// and removes it. When that .jsonl.gz already exists (an earlier version wrote
// an hour again after the clock went back), the data is appended as another
// gzip member; gzip readers read concatenated members as one stream.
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

// prune removes the compressed files, of any node, whose hour ended before
// the retention period, and then the oldest ones while the traffic audit
// files take more than the size limit. Files still being written or
// compressed count toward the limit but are never removed. A limit of 0
// turns its rule off.
func (w *Writer) prune(now time.Time) {
	limits := w.limits()
	if limits.RetentionDays <= 0 && limits.MaxTotalBytes <= 0 {
		return
	}
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			common.SysError(common.LogText("traffic audit cleanup failed: %s", err.Error()))
		}
		return
	}
	type archive struct {
		name string
		file auditFile
		size int64
	}
	var archives []archive
	var total int64
	cutoff := now.AddDate(0, 0, -limits.RetentionDays)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || !strings.HasPrefix(entry.Name(), filePrefix) {
			continue
		}
		total += info.Size()
		file, ok := parseFileName(entry.Name())
		if !ok || file.ext != gzipExt {
			continue
		}
		hour, err := time.ParseInLocation(hourLayout, file.hour, now.Location())
		if err != nil {
			continue
		}
		if limits.RetentionDays > 0 && !hour.Add(time.Hour).After(cutoff) {
			if w.remove(entry.Name()) {
				total -= info.Size()
			}
			continue
		}
		archives = append(archives, archive{name: entry.Name(), file: file, size: info.Size()})
	}
	if limits.MaxTotalBytes <= 0 || total <= limits.MaxTotalBytes {
		return
	}
	slices.SortFunc(archives, func(a, b archive) int {
		return cmp.Or(strings.Compare(a.file.hour, b.file.hour), cmp.Compare(a.file.part, b.file.part))
	})
	for _, archive := range archives {
		if total <= limits.MaxTotalBytes {
			return
		}
		if w.remove(archive.name) {
			total -= archive.size
		}
	}
}

// remove deletes a compressed file and reports whether it is gone; another
// node sharing the folder may have deleted it first.
func (w *Writer) remove(name string) bool {
	err := os.Remove(filepath.Join(w.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		common.SysError(common.LogText("traffic audit cleanup failed: %s", err.Error()))
		return false
	}
	return true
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

// Close stops maintenance and closes the current file, which the next process
// compresses.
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
	w := NewWriter(filepath.Join(*common.LogDir, DirName), common.NodeName, time.Now, operation_setting.GetTrafficAuditLimits)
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
