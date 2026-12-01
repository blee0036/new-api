package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoveOldLogFilesByAgeAndTotalSize(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	// Name, days since the last write, and size. The active file is the
	// oldest to show that it is never deleted.
	files := []struct {
		name    string
		ageDays int
		size    int
	}{
		{"oneapi-20261101000000.log", 30, 100},
		{"oneapi-20261120000000.log", 10, 100},
		{"oneapi-20261125000000.log", 5, 100},
		{"oneapi-20261130000000.log", 1, 100},
		{"oneapi-20261201000000.log", 0, 100},
	}
	const active = "oneapi-20261101000000.log"
	tests := []struct {
		name          string
		retentionDays int
		maxTotalBytes int64
		kept          []string
	}{
		{
			name: "no limits keep every file",
			kept: []string{"oneapi-20261101000000.log", "oneapi-20261120000000.log", "oneapi-20261125000000.log", "oneapi-20261130000000.log", "oneapi-20261201000000.log"},
		},
		{
			name:          "retention deletes files not written to for longer",
			retentionDays: 7,
			kept:          []string{"oneapi-20261101000000.log", "oneapi-20261125000000.log", "oneapi-20261130000000.log", "oneapi-20261201000000.log"},
		},
		{
			name:          "total size deletes the least recently written files until the rest fit",
			maxTotalBytes: 300,
			kept:          []string{"oneapi-20261101000000.log", "oneapi-20261130000000.log", "oneapi-20261201000000.log"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			originalLogDir := *common.LogDir
			*common.LogDir = dir
			currentLogPathMu.Lock()
			originalLogPath := currentLogPath
			currentLogPath = filepath.Join(dir, active)
			currentLogPathMu.Unlock()
			t.Cleanup(func() {
				*common.LogDir = originalLogDir
				currentLogPathMu.Lock()
				currentLogPath = originalLogPath
				currentLogPathMu.Unlock()
			})
			for _, file := range files {
				path := filepath.Join(dir, file.name)
				require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", file.size)), 0o600))
				modTime := now.AddDate(0, 0, -file.ageDays)
				require.NoError(t, os.Chtimes(path, modTime, modTime))
			}
			require.NoError(t, os.WriteFile(filepath.Join(dir, "unrelated.txt"), []byte(strings.Repeat("x", 1000)), 0o600))

			RemoveOldLogFiles(now, tt.retentionDays, tt.maxTotalBytes)

			remaining, err := ListLogFiles()
			require.NoError(t, err)
			var kept []string
			for _, file := range remaining {
				kept = append(kept, file.Name)
			}
			assert.ElementsMatch(t, tt.kept, kept)
			assert.FileExists(t, filepath.Join(dir, "unrelated.txt"))
		})
	}
}
