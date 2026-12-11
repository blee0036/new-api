package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// sha256Header is the object metadata holding the SHA-256 of the uploaded
// file. A later run compares it before it deletes a file whose upload it
// finds already done, and never overwrites an object with other content.
const sha256Header = "X-Amz-Meta-Sha256"

// candidate is a log file old enough to back up.
type candidate struct {
	Path    string
	Key     string
	Size    int64
	ModTime time.Time
}

// findFiles lists the regular files in cfg.LogDir that match an INCLUDE
// pattern and were last modified more than cfg.OlderThan before now.
func findFiles(cfg config, now time.Time) ([]candidate, error) {
	cutoff := now.Add(-cfg.OlderThan)
	seen := make(map[string]bool)
	var files []candidate
	for _, pattern := range cfg.Include {
		matches, err := filepath.Glob(filepath.Join(cfg.LogDir, filepath.FromSlash(pattern)))
		if err != nil {
			return nil, fmt.Errorf("INCLUDE pattern %q: %w", pattern, err)
		}
		for _, match := range matches {
			if seen[match] {
				continue
			}
			seen[match] = true
			info, err := os.Lstat(match)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() || !info.ModTime().Before(cutoff) {
				continue
			}
			rel, err := filepath.Rel(cfg.LogDir, match)
			if err != nil {
				return nil, err
			}
			files = append(files, candidate{
				Path:    match,
				Key:     path.Join(cfg.Prefix, filepath.ToSlash(rel)),
				Size:    info.Size(),
				ModTime: info.ModTime(),
			})
		}
	}
	slices.SortFunc(files, func(a, b candidate) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

func newClient(cfg config) (*minio.Client, error) {
	return minio.New(cfg.Endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       cfg.Secure,
		Region:       cfg.Region,
		BucketLookup: cfg.BucketLookup,
		Transport:    cfg.transport,
	})
}

type summary struct {
	Uploaded      int
	UploadedBytes int64
	AlreadyStored int
	Failed        int
}

// backupAll backs up the files with cfg.Concurrency uploads at a time and logs
// one line per file.
func backupAll(ctx context.Context, client *minio.Client, cfg config, files []candidate) summary {
	var (
		mu     sync.Mutex
		result summary
		wg     sync.WaitGroup
	)
	jobs := make(chan candidate)
	for range cfg.Concurrency {
		wg.Go(func() {
			for f := range jobs {
				uploaded, err := backupFile(ctx, client, cfg, f)
				target := fmt.Sprintf("s3://%s/%s", cfg.Bucket, f.Key)
				mu.Lock()
				switch {
				case err != nil:
					result.Failed++
					log.Printf("FAILED %s -> %s: %v", f.Path, target, err)
				case uploaded:
					result.Uploaded++
					result.UploadedBytes += f.Size
					log.Printf("uploaded %s -> %s (%s), deleted the local file", f.Path, target, formatSize(f.Size))
				default:
					result.AlreadyStored++
					log.Printf("%s already holds %s, deleted the local file", target, f.Path)
				}
				mu.Unlock()
			}
		})
	}
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		jobs <- f
	}
	close(jobs)
	wg.Wait()
	return result
}

// backupFile uploads f unless the bucket already holds the same content, and
// then deletes it. It reports whether it uploaded the file. The local file is
// kept on any error, when the key holds other content, and when the file
// changed after it was listed.
func backupFile(ctx context.Context, client *minio.Client, cfg config, f candidate) (bool, error) {
	sum, err := fileSHA256(f.Path)
	if err != nil {
		return false, err
	}

	uploaded := false
	stored, err := client.StatObject(ctx, cfg.Bucket, f.Key, minio.StatObjectOptions{})
	switch {
	case err == nil:
		if stored.Size != f.Size || stored.Metadata.Get(sha256Header) != sum {
			return false, errors.New("the key already holds other content; the local file is kept")
		}
	case minio.ToErrorResponse(err).Code == minio.NoSuchKey:
		file, err := os.Open(f.Path)
		if err != nil {
			return false, err
		}
		// Content-MD5 makes the store reject a body that arrives damaged.
		info, err := client.PutObject(ctx, cfg.Bucket, f.Key, file, f.Size, minio.PutObjectOptions{
			SendContentMd5: true,
			UserMetadata:   map[string]string{"sha256": sum},
		})
		_ = file.Close()
		if err != nil {
			return false, fmt.Errorf("upload: %w", err)
		}
		if info.Size != f.Size {
			return false, fmt.Errorf("the store took %d of %d bytes", info.Size, f.Size)
		}
		uploaded = true
	default:
		return false, fmt.Errorf("look up the key: %w", err)
	}

	info, err := os.Lstat(f.Path)
	if err != nil {
		return uploaded, err
	}
	if info.Size() != f.Size || !info.ModTime().Equal(f.ModTime) {
		return uploaded, errors.New("the file changed while it was backed up; the local file is kept")
	}
	if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return uploaded, fmt.Errorf("delete: %w", err)
	}
	return uploaded, nil
}

func fileSHA256(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func formatSize(size int64) string {
	value, unit := float64(size), 0
	units := []string{"B", "KB", "MB", "GB", "TB"}
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", size)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
