package main

import (
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"github.com/minio/minio-go/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLog(t *testing.T, dir, name, content string, modTime time.Time) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	require.NoError(t, os.Chtimes(path, modTime, modTime))
}

func TestBackupUploadsOldLogsAndDeletesThemWithoutOverwriting(t *testing.T) {
	backend := s3mem.New()
	require.NoError(t, backend.CreateBucket("logs"))
	server := httptest.NewTLSServer(gofakes3.New(backend).Server())
	defer server.Close()

	dir := t.TempDir()
	now := time.Now()
	old, recent := now.Add(-10*24*time.Hour), now.Add(-time.Hour)
	writeLog(t, dir, "traffic-audit/traffic-audit-n-2026110110.jsonl.gz", "audit", old)
	writeLog(t, dir, "traffic-audit/traffic-audit-n-2026110111.jsonl", "not compressed", old)
	writeLog(t, dir, "oneapi-20261101.log", "server log", old)
	writeLog(t, dir, "oneapi-20261102.log", "local content", old)
	writeLog(t, dir, "oneapi-20261202.log", "recent", recent)

	cfg := config{
		LogDir:       dir,
		Include:      []string{"traffic-audit/*.jsonl.gz", "oneapi-*.log"},
		OlderThan:    7 * 24 * time.Hour,
		Concurrency:  2,
		Endpoint:     strings.TrimPrefix(server.URL, "https://"),
		Secure:       true,
		Region:       "us-east-1",
		Bucket:       "logs",
		AccessKey:    "key",
		SecretKey:    "secret",
		Prefix:       "node-1",
		BucketLookup: minio.BucketLookupPath,
		transport:    server.Client().Transport,
	}
	client, err := newClient(cfg)
	require.NoError(t, err)
	ctx := context.Background()
	// Another node already stored a different file under the same key.
	_, err = client.PutObject(ctx, "logs", "node-1/oneapi-20261102.log", strings.NewReader("other content"), 13, minio.PutObjectOptions{})
	require.NoError(t, err)
	objectText := func(key string) string {
		object, err := client.GetObject(ctx, "logs", key, minio.GetObjectOptions{})
		require.NoError(t, err)
		defer object.Close()
		data, err := io.ReadAll(object)
		require.NoError(t, err)
		return string(data)
	}

	files, err := findFiles(cfg, now)
	require.NoError(t, err)
	var keys []string
	for _, f := range files {
		keys = append(keys, f.Key)
	}
	assert.Equal(t, []string{"node-1/oneapi-20261101.log", "node-1/oneapi-20261102.log", "node-1/traffic-audit/traffic-audit-n-2026110110.jsonl.gz"}, keys)

	assert.Equal(t, summary{Uploaded: 2, UploadedBytes: 15, Failed: 1}, backupAll(ctx, client, cfg, files))
	assert.Equal(t, "audit", objectText("node-1/traffic-audit/traffic-audit-n-2026110110.jsonl.gz"))
	assert.Equal(t, "server log", objectText("node-1/oneapi-20261101.log"))
	assert.Equal(t, "other content", objectText("node-1/oneapi-20261102.log"), "an object is never overwritten")
	for name, kept := range map[string]bool{
		"traffic-audit/traffic-audit-n-2026110110.jsonl.gz": false,
		"traffic-audit/traffic-audit-n-2026110111.jsonl":    true,
		"oneapi-20261101.log":                               false,
		"oneapi-20261102.log":                               true,
		"oneapi-20261202.log":                               true,
	} {
		_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
		assert.Equal(t, kept, err == nil, name)
	}

	// A run that uploaded a file but could not delete it leaves the file for
	// the next run, which finds the same content stored and deletes it.
	writeLog(t, dir, "oneapi-20261101.log", "server log", old)
	files, err = findFiles(cfg, now)
	require.NoError(t, err)
	assert.Equal(t, summary{AlreadyStored: 1, Failed: 1}, backupAll(ctx, client, cfg, files))
	assert.NoFileExists(t, filepath.Join(dir, "oneapi-20261101.log"))
	assert.FileExists(t, filepath.Join(dir, "oneapi-20261102.log"))
}

func TestLoadConfigReadsEnvFileWithEnvironmentFirst(t *testing.T) {
	keys := []string{"LOG_DIR", "INCLUDE", "OLDER_THAN_DAYS", "UPLOAD_CONCURRENCY", "S3_ENDPOINT", "S3_REGION",
		"S3_BUCKET", "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY", "S3_PREFIX", "S3_BUCKET_LOOKUP"}
	for _, key := range keys {
		t.Setenv(key, "") // restores the variable after the test
		require.NoError(t, os.Unsetenv(key))
	}
	t.Setenv("S3_BUCKET", "from-environment")
	envPath := filepath.Join(t.TempDir(), ".env")
	require.NoError(t, os.WriteFile(envPath, []byte(`# backup settings
LOG_DIR=/data/logs
export S3_ENDPOINT="https://s3.us-west-004.backblazeb2.com"
S3_REGION='us-west-004'
S3_BUCKET=from-file
S3_ACCESS_KEY_ID=key-id
S3_SECRET_ACCESS_KEY=se=cret
S3_PREFIX=/node-1/
OLDER_THAN_DAYS=3
`), 0o600))

	require.NoError(t, loadEnvFile(envPath))
	cfg, err := loadConfig()
	require.NoError(t, err)
	assert.Equal(t, "/data/logs", cfg.LogDir)
	assert.Equal(t, []string{"traffic-audit/*.jsonl.gz", "oneapi-*.log"}, cfg.Include)
	assert.Equal(t, 3*24*time.Hour, cfg.OlderThan)
	assert.Equal(t, 4, cfg.Concurrency)
	assert.Equal(t, "s3.us-west-004.backblazeb2.com", cfg.Endpoint)
	assert.True(t, cfg.Secure)
	assert.Equal(t, "us-west-004", cfg.Region)
	assert.Equal(t, "from-environment", cfg.Bucket)
	assert.Equal(t, "se=cret", cfg.SecretKey)
	assert.Equal(t, "node-1", cfg.Prefix)

	for name, value := range map[string]string{
		"OLDER_THAN_DAYS": "0",
		"INCLUDE":         "../etc/*",
		"S3_ENDPOINT":     "https://s3.example.com/bucket",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			_, err := loadConfig()
			assert.ErrorContains(t, err, name)
		})
	}
}
