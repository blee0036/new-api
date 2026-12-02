package trafficaudit

import (
	"bytes"
	"encoding/base64"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

const contextKey = "traffic_audit_recorder"

// upstreamRequestIDHeaders are the response headers in which upstreams return
// the id of a request, such as Azure's apim-request-id. The record lists them
// apart from the full headers so an upstream's id can be looked up directly.
var upstreamRequestIDHeaders = []string{
	"Apim-Request-Id",
	"X-Ms-Request-Id",
	"X-Request-Id",
	"Request-Id",
	"X-Amzn-Requestid",
	"X-Amz-Request-Id",
	"Cf-Ray",
	common.RequestIdKey,
}

// Body is a request or response body. Text holds it as is when it is UTF-8
// and in base64 otherwise, so the record keeps every byte. A client body the
// upstream calls already hold has no text, and Omitted says why.
type Body struct {
	Size     int    `json:"size"`
	Encoding string `json:"encoding,omitempty"`
	Text     string `json:"text,omitempty"`
	Omitted  string `json:"omitted,omitempty"`
}

// The reasons a client body is left out of the record.
const (
	OmittedSentUpstream   = "sent upstream"
	OmittedSameAsUpstream = "same as upstream response"
)

func newBody(data []byte) *Body {
	if utf8.Valid(data) {
		return &Body{Size: len(data), Text: string(data)}
	}
	return &Body{Size: len(data), Encoding: "base64", Text: base64.StdEncoding.EncodeToString(data)}
}

// exchange is the client side of a request. To keep records small, it leaves
// out what the upstream calls already hold: the request body once an upstream
// request carried a body, and the reply's headers and body where they equal
// those of the last upstream response.
type exchange struct {
	Headers   map[string]string `json:"headers"`
	Body      *Body             `json:"body,omitempty"`
	BodyError string            `json:"body_error,omitempty"`
}

type upstreamRecord struct {
	Attempt         int               `json:"attempt"`
	ChannelID       int               `json:"channel_id"`
	ChannelType     int               `json:"channel_type"`
	ChannelName     string            `json:"channel_name,omitempty"`
	UpstreamModel   string            `json:"upstream_model,omitempty"`
	StartTime       string            `json:"start_time"`
	DurationMs      int64             `json:"duration_ms"`
	Method          string            `json:"method"`
	URL             string            `json:"url"`
	RequestHeaders  map[string]string `json:"request_headers"`
	RequestBody     *Body             `json:"request_body,omitempty"`
	Status          int               `json:"status,omitempty"`
	ResponseHeaders map[string]string `json:"response_headers,omitempty"`
	ResponseBody    *Body             `json:"response_body,omitempty"`
	Error           string            `json:"error,omitempty"`

	// requestIDs are the values of the response's upstreamRequestIDHeaders,
	// which the record lists once for all calls.
	requestIDs []string
}

type record struct {
	Time               string           `json:"time"`
	StartTime          string           `json:"start_time"`
	DurationMs         int64            `json:"duration_ms"`
	Node               string           `json:"node"`
	RequestID          string           `json:"request_id"`
	UserID             int              `json:"user_id"`
	Username           string           `json:"username,omitempty"`
	TokenID            int              `json:"token_id,omitempty"`
	TokenName          string           `json:"token_name,omitempty"`
	TokenKeyMasked     string           `json:"token_key_masked,omitempty"`
	Group              string           `json:"group,omitempty"`
	ClientIP           string           `json:"client_ip"`
	Method             string           `json:"method"`
	Path               string           `json:"path"`
	Model              string           `json:"model,omitempty"`
	Status             int              `json:"status"`
	ClientRequest      exchange         `json:"client_request"`
	ClientResponse     exchange         `json:"client_response"`
	UpstreamCalls      []upstreamRecord `json:"upstream_calls"`
	UpstreamRequestIDs []string         `json:"upstream_request_ids,omitempty"`
}

// Recorder collects the audit record of one client request.
type Recorder struct {
	writer         *Writer
	start          time.Time
	method         string
	path           string
	requestHeaders map[string]string
	requestBody    []byte
	bodyError      string
	response       *responseCapture

	mu    sync.Mutex
	calls []*UpstreamCall
}

// Begin starts recording the request when the traffic audit is on. Call it
// after authentication and before anything rewrites the stored request body,
// so that the record keeps the body the client sent. It returns nil when the
// audit is off or the request is a WebSocket upgrade.
func Begin(c *gin.Context) *Recorder {
	if !operation_setting.TrafficAuditEnabled() || c.IsWebsocket() {
		return nil
	}
	writer := activeWriter.Load()
	if writer == nil {
		return nil
	}
	r := &Recorder{
		writer:         writer,
		start:          time.Now(),
		method:         c.Request.Method,
		path:           relaycommon.SanitizeURLForLog(c.Request.URL.RequestURI()),
		requestHeaders: maskedHeaders(c.Request.Header),
	}
	storage, err := common.GetBodyStorage(c)
	if err == nil {
		var raw []byte
		raw, err = storage.Bytes()
		r.requestBody = slices.Clone(raw)
	}
	if err != nil {
		r.bodyError = err.Error()
	}
	r.response = &responseCapture{ResponseWriter: c.Writer}
	c.Writer = r.response
	c.Set(contextKey, r)
	return r
}

var lastWriteFailure atomic.Int64

// Finish writes the record once the handlers have answered the client.
func (r *Recorder) Finish(c *gin.Context) {
	if r == nil {
		return
	}
	// The client gets the end of the answer before the record is written.
	c.Writer.Flush()

	end := time.Now()
	tokenKey := common.GetContextKeyString(c, constant.ContextKeyTokenKey)
	rec := record{
		Time:           end.Format(time.RFC3339Nano),
		StartTime:      r.start.Format(time.RFC3339Nano),
		DurationMs:     end.Sub(r.start).Milliseconds(),
		Node:           common.NodeName,
		RequestID:      c.GetString(common.RequestIdKey),
		UserID:         c.GetInt("id"),
		Username:       common.GetContextKeyString(c, constant.ContextKeyUserName),
		TokenID:        common.GetContextKeyInt(c, constant.ContextKeyTokenId),
		TokenName:      c.GetString("token_name"),
		TokenKeyMasked: model.MaskTokenKey(tokenKey),
		Group:          common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
		ClientIP:       c.ClientIP(),
		Method:         r.method,
		Path:           r.path,
		Model:          common.GetContextKeyString(c, constant.ContextKeyOriginalModel),
		Status:         c.Writer.Status(),
		ClientRequest: exchange{
			Headers:   r.requestHeaders,
			BodyError: r.bodyError,
		},
		ClientResponse: exchange{Headers: maskedHeaders(c.Writer.Header())},
	}

	r.mu.Lock()
	calls := slices.Clone(r.calls)
	r.mu.Unlock()
	rec.UpstreamCalls = make([]upstreamRecord, len(calls))
	sentBody := false
	var lastResponse *upstreamRecord
	for i, call := range calls {
		rec.UpstreamCalls[i] = call.snapshot()
		upstream := &rec.UpstreamCalls[i]
		sentBody = sentBody || upstream.RequestBody != nil
		if upstream.ResponseBody != nil {
			lastResponse = upstream
		}
		for _, id := range upstream.requestIDs {
			if !slices.Contains(rec.UpstreamRequestIDs, id) {
				rec.UpstreamRequestIDs = append(rec.UpstreamRequestIDs, id)
			}
		}
	}

	switch {
	case r.bodyError != "":
	case sentBody:
		rec.ClientRequest.Body = &Body{Size: len(r.requestBody), Omitted: OmittedSentUpstream}
	default:
		rec.ClientRequest.Body = newBody(r.requestBody)
	}
	r.response.mu.Lock()
	rec.ClientResponse.Body = newBody(r.response.body.Bytes())
	r.response.mu.Unlock()
	if lastResponse != nil {
		maps.DeleteFunc(rec.ClientResponse.Headers, func(name, value string) bool {
			upstreamValue, ok := lastResponse.ResponseHeaders[name]
			return ok && upstreamValue == value
		})
		if *rec.ClientResponse.Body == *lastResponse.ResponseBody {
			rec.ClientResponse.Body = &Body{Size: lastResponse.ResponseBody.Size, Omitted: OmittedSameAsUpstream}
		}
	}

	line, err := common.Marshal(rec)
	if err != nil {
		common.SysError(common.LogText("traffic audit record encoding failed: %s", err.Error()))
		return
	}
	if err := r.writer.Write(line); err != nil {
		// A full disk fails every request; one line a minute is enough.
		now := end.Unix()
		last := lastWriteFailure.Load()
		if now-last >= 60 && lastWriteFailure.CompareAndSwap(last, now) {
			common.SysError(common.LogText("traffic audit write failed: %s", err.Error()))
		}
	}
}

// responseCapture passes what the gateway writes to the client through and
// keeps all of it for the record.
type responseCapture struct {
	gin.ResponseWriter
	mu   sync.Mutex
	body bytes.Buffer
}

func (w *responseCapture) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	w.mu.Lock()
	w.body.Write(data[:n])
	w.mu.Unlock()
	return n, err
}

func (w *responseCapture) WriteString(text string) (int, error) {
	n, err := w.ResponseWriter.WriteString(text)
	w.mu.Lock()
	w.body.WriteString(text[:n])
	w.mu.Unlock()
	return n, err
}

// Unwrap lets http.ResponseController reach the connection.
func (w *responseCapture) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// UpstreamTarget is the channel attempt an upstream call belongs to.
type UpstreamTarget struct {
	Attempt       int
	ChannelID     int
	ChannelType   int
	ChannelName   string
	UpstreamModel string
}

// UpstreamCall records one HTTP call to an upstream. Its methods do nothing
// on nil, which BeginUpstream returns when the request is not recorded.
type UpstreamCall struct {
	mu       sync.Mutex
	record   upstreamRecord
	start    time.Time
	end      time.Time
	request  bytes.Buffer
	response bytes.Buffer
	answered bool
}

// BeginUpstream records the call req is about to make, with the exact body it
// sends. Call it once the request is final, right before it is sent.
func BeginUpstream(c *gin.Context, req *http.Request, target UpstreamTarget) *UpstreamCall {
	if c == nil || req == nil {
		return nil
	}
	value, ok := c.Get(contextKey)
	if !ok {
		return nil
	}
	r, ok := value.(*Recorder)
	if !ok || r == nil {
		return nil
	}
	call := &UpstreamCall{
		start: time.Now(),
		record: upstreamRecord{
			Attempt:        target.Attempt,
			ChannelID:      target.ChannelID,
			ChannelType:    target.ChannelType,
			ChannelName:    target.ChannelName,
			UpstreamModel:  target.UpstreamModel,
			Method:         req.Method,
			URL:            relaycommon.SanitizeURLForLog(req.URL.String()),
			RequestHeaders: maskedHeaders(req.Header),
		},
	}
	switch {
	case req.Body == nil || req.Body == http.NoBody:
	case req.GetBody != nil:
		// A replayable body is read from its own copy; the send is untouched.
		body, err := req.GetBody()
		if err == nil {
			_, err = call.request.ReadFrom(body)
			_ = body.Close()
		}
		if err != nil {
			call.record.Error = "read request body: " + err.Error()
		}
	default:
		req.Body = &requestTee{ReadCloser: req.Body, call: call}
	}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
	return call
}

// Fail records a call that got no response.
func (u *UpstreamCall) Fail(reason string) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.end = time.Now()
	u.record.Error = reason
}

// Respond records the response head and wraps resp.Body so that the record
// keeps every byte the relay reads from it.
func (u *UpstreamCall) Respond(resp *http.Response) {
	if u == nil || resp == nil {
		return
	}
	var ids []string
	for _, name := range upstreamRequestIDHeaders {
		if id := resp.Header.Get(name); id != "" {
			ids = append(ids, id)
		}
	}
	u.mu.Lock()
	u.record.Status = resp.StatusCode
	u.record.ResponseHeaders = maskedHeaders(resp.Header)
	u.record.requestIDs = ids
	u.answered = true
	u.mu.Unlock()
	if resp.Body != nil {
		resp.Body = &responseTee{ReadCloser: resp.Body, call: u}
	}
}

func (u *UpstreamCall) snapshot() upstreamRecord {
	u.mu.Lock()
	defer u.mu.Unlock()
	upstream := u.record
	upstream.StartTime = u.start.Format(time.RFC3339Nano)
	end := u.end
	if end.IsZero() {
		end = time.Now()
	}
	upstream.DurationMs = end.Sub(u.start).Milliseconds()
	if u.request.Len() > 0 {
		upstream.RequestBody = newBody(u.request.Bytes())
	}
	if u.answered {
		upstream.ResponseBody = newBody(u.response.Bytes())
	}
	return upstream
}

type requestTee struct {
	io.ReadCloser
	call *UpstreamCall
}

func (t *requestTee) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.call.mu.Lock()
	t.call.request.Write(p[:n])
	t.call.mu.Unlock()
	return n, err
}

type responseTee struct {
	io.ReadCloser
	call *UpstreamCall
}

func (t *responseTee) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.call.mu.Lock()
	t.call.response.Write(p[:n])
	if err == io.EOF && t.call.end.IsZero() {
		t.call.end = time.Now()
	}
	t.call.mu.Unlock()
	return n, err
}

func (t *responseTee) Close() error {
	t.call.mu.Lock()
	if t.call.end.IsZero() {
		t.call.end = time.Now()
	}
	t.call.mu.Unlock()
	return t.ReadCloser.Close()
}

// maskedHeaders flattens headers for the record and masks every credential:
// the value of a header whose name suggests a secret keeps only the few
// characters model.MaskTokenKey shows, enough to tell keys apart.
func maskedHeaders(header http.Header) map[string]string {
	flat := make(map[string]string, len(header))
	for name, values := range header {
		value := strings.Join(values, ", ")
		if isCredentialHeader(name) {
			value = maskCredential(value)
		}
		flat[name] = value
	}
	return flat
}

func isCredentialHeader(name string) bool {
	lower := strings.ToLower(name)
	for _, part := range []string{"auth", "secret", "cookie", "password", "credential", "signature"} {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return strings.HasSuffix(lower, "key") || strings.HasSuffix(lower, "token")
}

// maskCredential keeps an authorization scheme such as "Bearer" readable and
// masks the credential after it.
func maskCredential(value string) string {
	scheme, credential, found := strings.Cut(value, " ")
	if found && scheme != "" && !strings.ContainsAny(scheme, "=;,:") {
		return scheme + " " + model.MaskTokenKey(strings.TrimSpace(credential))
	}
	return model.MaskTokenKey(value)
}
