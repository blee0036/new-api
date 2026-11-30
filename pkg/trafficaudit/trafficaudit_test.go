package trafficaudit_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/pkg/trafficaudit"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	var reader io.Reader = file
	if strings.HasSuffix(path, ".gz") {
		zr, err := gzip.NewReader(file)
		require.NoError(t, err)
		defer zr.Close()
		reader = zr
	}
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	return string(data)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
}

func TestWriterCompressesPastHourAndKeepsCurrentHourPlain(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 14, 59, 0, 0, time.Local)
	writer := trafficaudit.NewWriter(dir, "node-a", func() time.Time { return now }, func() int { return 0 })

	require.NoError(t, writer.Write([]byte(`{"n":1}`)))
	now = now.Add(2 * time.Minute)
	require.NoError(t, writer.Write([]byte(`{"n":2}`)))
	writer.Maintain()
	writer.Close()

	assert.Equal(t, "{\"n\":1}\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113014.jsonl.gz")))
	assert.Equal(t, "{\"n\":2}\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113015.jsonl")))
	assert.NoFileExists(t, filepath.Join(dir, "traffic-audit-node-a-2026113014.jsonl"))
	assert.NoFileExists(t, filepath.Join(dir, "traffic-audit-node-a-2026113014.jsonl.compressing"))
}

func TestWriterCompressesOnlyThisNodesLeftovers(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "traffic-audit-node-a-2026113010.jsonl", "ten\n")
	writeFile(t, dir, "traffic-audit-node-a-2026113011.jsonl.compressing", "eleven\n")
	writeFile(t, dir, "traffic-audit-node-a-2026113014.jsonl", "current\n")
	writeFile(t, dir, "traffic-audit-node-a-b-2026113010.jsonl", "other node\n")
	// The hour was compressed before and written again after the clock went back.
	writeFile(t, dir, "traffic-audit-node-a-2026113012.jsonl", "twelve again\n")
	var earlier bytes.Buffer
	zw := gzip.NewWriter(&earlier)
	_, err := zw.Write([]byte("twelve\n"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	writeFile(t, dir, "traffic-audit-node-a-2026113012.jsonl.gz", earlier.String())

	now := time.Date(2026, 11, 30, 14, 30, 0, 0, time.Local)
	writer := trafficaudit.NewWriter(dir, "node-a", func() time.Time { return now }, func() int { return 0 })
	writer.Maintain()
	writer.Close()

	assert.Equal(t, "ten\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113010.jsonl.gz")))
	assert.Equal(t, "eleven\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113011.jsonl.gz")))
	assert.Equal(t, "twelve\ntwelve again\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113012.jsonl.gz")))
	assert.Equal(t, "current\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-2026113014.jsonl")))
	assert.Equal(t, "other node\n", readFile(t, filepath.Join(dir, "traffic-audit-node-a-b-2026113010.jsonl")))
}

func TestWriterRemovesCompressedFilesPastRetention(t *testing.T) {
	files := []string{
		"traffic-audit-node-a-2026112913.jsonl.gz",
		"traffic-audit-node-a-2026112914.jsonl.gz",
		"traffic-audit-node-b-2026112001.jsonl.gz",
		"traffic-audit-node-a-2026113013.jsonl.gz",
	}
	tests := []struct {
		name string
		days int
		kept []string
	}{
		{name: "zero days keeps every file", days: 0, kept: files},
		{
			name: "one day removes hours that ended a day ago, of any node",
			days: 1,
			kept: []string{"traffic-audit-node-a-2026112914.jsonl.gz", "traffic-audit-node-a-2026113013.jsonl.gz"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range files {
				writeFile(t, dir, name, "")
			}
			now := time.Date(2026, 11, 30, 14, 30, 0, 0, time.Local)
			writer := trafficaudit.NewWriter(dir, "node-a", func() time.Time { return now }, func() int { return tt.days })
			writer.Maintain()
			writer.Close()

			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			var kept []string
			for _, entry := range entries {
				kept = append(kept, entry.Name())
			}
			assert.ElementsMatch(t, tt.kept, kept)
		})
	}
}

// auditRecord is the part of a record the relay test checks.
type auditRecord struct {
	RequestID      string `json:"request_id"`
	UserID         int    `json:"user_id"`
	TokenID        int    `json:"token_id"`
	TokenName      string `json:"token_name"`
	TokenKeyMasked string `json:"token_key_masked"`
	Status         int    `json:"status"`
	ClientRequest  struct {
		Headers map[string]string `json:"headers"`
		Body    trafficaudit.Body `json:"body"`
	} `json:"client_request"`
	ClientResponse struct {
		Body trafficaudit.Body `json:"body"`
	} `json:"client_response"`
	UpstreamCalls []struct {
		Attempt            int               `json:"attempt"`
		ChannelID          int               `json:"channel_id"`
		URL                string            `json:"url"`
		RequestHeaders     map[string]string `json:"request_headers"`
		RequestBody        trafficaudit.Body `json:"request_body"`
		Status             int               `json:"status"`
		UpstreamRequestIDs map[string]string `json:"upstream_request_ids"`
		ResponseBody       trafficaudit.Body `json:"response_body"`
	} `json:"upstream_calls"`
	UpstreamRequestIDs []string `json:"upstream_request_ids"`
}

func TestTrafficAuditRecordsRelayRequestWithMaskedCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	logDir := t.TempDir()
	originalLogDir, originalNode := *common.LogDir, common.NodeName
	*common.LogDir, common.NodeName = logDir, "node-a"
	settings := config.GlobalConfig.Get(operation_setting.TrafficAuditSettingName)
	require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"enabled": "true"}))
	operation_setting.SyncTrafficAuditSetting()
	trafficaudit.Start()
	t.Cleanup(func() {
		trafficaudit.Close()
		require.NoError(t, config.UpdateConfigFromMap(settings, map[string]string{"enabled": "false"}))
		operation_setting.SyncTrafficAuditSetting()
		*common.LogDir, common.NodeName = originalLogDir, originalNode
	})

	const (
		tokenKey     = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKL"
		channelKey   = "azure-channel-secret-0123456789"
		clientBody   = `{"model":"gpt-4o","messages":[{"role":"user","content":"你好"}]}`
		upstreamBody = `{"messages":[{"role":"user","content":"你好"}],"max_tokens":16}`
		upstreamSSE  = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Apim-Request-Id", "azure-request-1")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamSSE)
	}))
	defer upstream.Close()

	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "gateway-request-1")
		c.Set("id", 7)
		c.Set("token_id", 9)
		c.Set("token_name", "ops")
		c.Set("token_key", tokenKey)
	})
	engine.POST("/v1/chat/completions", middleware.TrafficAudit(), func(c *gin.Context) {
		req, err := http.NewRequest(http.MethodPost, upstream.URL+"/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21", strings.NewReader(upstreamBody))
		require.NoError(t, err)
		req.Header.Set("Api-Key", channelKey)
		info := &relaycommon.RelayInfo{
			RetryIndex:  1,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 3, ChannelType: constant.ChannelTypeAzure},
		}
		resp, err := channel.DoRequest(c, req, info)
		require.NoError(t, err)
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		c.Data(http.StatusOK, "text/event-stream", answer)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(clientBody))
	request.Header.Set("Authorization", "Bearer sk-"+tokenKey)
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(httptest.NewRecorder(), request)
	trafficaudit.Close()

	// Read every file, so that a request finishing on the hour still counts.
	paths, err := filepath.Glob(filepath.Join(logDir, trafficaudit.DirName, "traffic-audit-node-a-*"))
	require.NoError(t, err)
	var data strings.Builder
	for _, path := range paths {
		data.WriteString(readFile(t, path))
	}
	scanner := bufio.NewScanner(strings.NewReader(data.String()))
	scanner.Buffer(nil, 1<<20)
	require.True(t, scanner.Scan())
	line := scanner.Text()
	assert.False(t, scanner.Scan(), "one record per client request")
	assert.NotContains(t, line, tokenKey)
	assert.NotContains(t, line, channelKey)

	var rec auditRecord
	require.NoError(t, common.UnmarshalJsonStr(line, &rec))
	assert.Equal(t, "gateway-request-1", rec.RequestID)
	assert.Equal(t, 7, rec.UserID)
	assert.Equal(t, 9, rec.TokenID)
	assert.Equal(t, "ops", rec.TokenName)
	assert.Equal(t, "abcd**********IJKL", rec.TokenKeyMasked)
	assert.Equal(t, http.StatusOK, rec.Status)
	assert.Equal(t, "Bearer sk-a**********IJKL", rec.ClientRequest.Headers["Authorization"])
	assert.Equal(t, clientBody, rec.ClientRequest.Body.Text)
	assert.Equal(t, upstreamSSE, rec.ClientResponse.Body.Text)
	assert.Equal(t, []string{"azure-request-1"}, rec.UpstreamRequestIDs)

	require.Len(t, rec.UpstreamCalls, 1)
	call := rec.UpstreamCalls[0]
	assert.Equal(t, 1, call.Attempt)
	assert.Equal(t, 3, call.ChannelID)
	assert.Equal(t, upstream.URL+"/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21", call.URL)
	assert.Equal(t, "azur**********6789", call.RequestHeaders["Api-Key"])
	assert.Equal(t, upstreamBody, call.RequestBody.Text)
	assert.Equal(t, http.StatusOK, call.Status)
	assert.Equal(t, map[string]string{"apim-request-id": "azure-request-1"}, call.UpstreamRequestIDs)
	assert.Equal(t, upstreamSSE, call.ResponseBody.Text)
}
