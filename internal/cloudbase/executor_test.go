package cloudbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func pluginErrorFrom(t *testing.T, err error) *pluginabi.Error {
	t.Helper()
	var pluginErr *pluginabi.Error
	if !errors.As(err, &pluginErr) || pluginErr == nil {
		t.Fatalf("error type = %T (%v), want *pluginabi.Error", err, err)
	}
	return pluginErr
}

func executeRequest(t *testing.T, stream bool, model, payload string) []byte {
	t.Helper()
	raw, err := json.Marshal(executionRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{
			Model:           model,
			Payload:         []byte(payload),
			OriginalRequest: []byte(payload),
		},
		StreamID: "stream-1",
	})
	if err != nil {
		t.Fatalf("marshal executor request: %v", err)
	}
	_ = stream
	return raw
}

func TestExecuteNonStream(t *testing.T) {
	type observed struct {
		sync.Mutex
		path   string
		auth   string
		accept string
		body   map[string]any
		calls  int
	}
	seen := &observed{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		seen.Lock()
		seen.path = r.URL.Path
		seen.auth = r.Header.Get("Authorization")
		seen.accept = r.Header.Get("Accept")
		seen.body = decoded
		seen.calls++
		seen.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-123")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"hy4-flash","choices":[{"index":0,"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":14,"total_tokens":25}}`)
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	cfg.ModelGroup = "mygroup"
	p := configuredPlugin(t, cfg, nil)
	payload := `{"model":"cloudbase/hy4-flash","messages":[{"role":"user","content":"ping"}],"stream":true,"stream_options":{"include_usage":true}}`
	result, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4-flash", payload))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	response, ok := result.(pluginapi.ExecutorResponse)
	if !ok {
		t.Fatalf("response type = %T", result)
	}

	seen.Lock()
	defer seen.Unlock()
	if seen.calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", seen.calls)
	}
	if seen.path != "/v1/ai/mygroup/chat/completions" {
		t.Fatalf("path = %q", seen.path)
	}
	if seen.auth != "Bearer secret-api-key" {
		t.Fatalf("Authorization = %q", seen.auth)
	}
	if seen.accept != "application/json" {
		t.Fatalf("Accept = %q", seen.accept)
	}
	if seen.body["model"] != "hy4-flash" {
		t.Fatalf("upstream model = %#v", seen.body["model"])
	}
	if seen.body["stream"] != false {
		t.Fatalf("non-stream request stream = %#v, want false", seen.body["stream"])
	}
	if _, exists := seen.body["stream_options"]; exists {
		t.Fatal("stream_options must be removed from non-stream requests")
	}
	if seen.body["messages"] == nil {
		t.Fatal("messages were not preserved")
	}

	var responseBody map[string]any
	if err := json.Unmarshal(response.Payload, &responseBody); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if responseBody["model"] != "hy4-flash" {
		t.Fatalf("response model = %#v, want base model hy4-flash", responseBody["model"])
	}
	if response.Headers.Get("X-Request-Id") != "req-123" {
		t.Fatalf("x-request-id = %q", response.Headers.Get("X-Request-Id"))
	}
	snap := p.stats.snapshot()
	if snap.Requests != 1 || snap.Successes != 1 || snap.Failures != 0 {
		t.Fatalf("stats = %#v", snap)
	}
	if snap.PromptTokens != 11 || snap.CompletionTokens != 14 || snap.TotalTokens != 25 {
		t.Fatalf("token stats = %#v", snap)
	}
	if len(snap.Models) != 1 || snap.Models[0].Model != "cloudbase/hy4-flash" || snap.Models[0].TotalTokens != 25 {
		t.Fatalf("model stats = %#v", snap.Models)
	}
}

func TestExecuteEmbeddedErrors(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
		retryable  bool
		check      func(t *testing.T, err *pluginabi.Error)
	}{
		{
			name:       "openai auth error echoes secret",
			body:       `{"error":{"message":"Invalid API key secret-api-key","type":"authentication_error","code":"invalid_api_key"}}`,
			wantStatus: http.StatusUnauthorized,
			wantCode:   "invalid_api_key",
			check: func(t *testing.T, err *pluginabi.Error) {
				if strings.Contains(err.Message, "secret-api-key") {
					t.Fatalf("API key leaked in error: %q", err.Message)
				}
				if !strings.Contains(err.Message, "[REDACTED]") {
					t.Fatalf("secret was not redacted: %q", err.Message)
				}
			},
		},
		{
			name:       "gateway model disabled",
			body:       `{"code":"AI_MODEL_NOT_SUPPORTED","message":"model disabled","requestId":"req-1"}`,
			wantStatus: http.StatusForbidden,
			wantCode:   "AI_MODEL_NOT_SUPPORTED",
			check: func(t *testing.T, err *pluginabi.Error) {
				if !strings.Contains(err.Message, "资源点套餐") || !strings.Contains(err.Message, "req-1") {
					t.Fatalf("hint/request id missing: %q", err.Message)
				}
			},
		},
		{
			name:       "rate limited body",
			body:       `{"error":{"message":"quota exhausted","code":"rate_limit_exceeded"}}`,
			wantStatus: http.StatusTooManyRequests,
			wantCode:   "rate_limit_exceeded",
			retryable:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			cfg := DefaultConfig()
			cfg.BaseURL = server.URL
			cfg.APIKey = "secret-api-key"
			p := configuredPlugin(t, cfg, nil)
			_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4-flash", `{"model":"cloudbase/hy4-flash","messages":[]}`))
			if err == nil {
				t.Fatal("expected error")
			}
			pluginErr := pluginErrorFrom(t, err)
			if pluginErr.HTTPStatus != tc.wantStatus || pluginErr.Code != tc.wantCode || pluginErr.Retryable != tc.retryable {
				t.Fatalf("error = %#v", pluginErr)
			}
			if tc.check != nil {
				tc.check(t, pluginErr)
			}
			if calls.Load() != 1 {
				t.Fatalf("upstream calls = %d, want 1 (no retry)", calls.Load())
			}
			snap := p.stats.snapshot()
			if snap.Requests != 1 || snap.Successes != 0 || snap.Failures != 1 || snap.LastError == "" {
				t.Fatalf("failure stats = %#v", snap)
			}
		})
	}
}

func TestExecuteHTTPErrorRetryAfterAndNoRetry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down","code":"rate_limit_exceeded"}}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if pluginErr.HTTPStatus != http.StatusTooManyRequests || !pluginErr.Retryable || pluginErr.RetryAfterSeconds != 7 {
		t.Fatalf("error = %#v", pluginErr)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestExecuteNoRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalls.Add(1)
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = redirector.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if pluginErr.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", pluginErr.HTTPStatus)
	}
	if targetCalls.Load() != 0 {
		t.Fatal("plugin followed a redirect and could leak credentials")
	}
}

func TestExecuteUnknownModelAndNotConfigured(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/not-a-model", `{"messages":[]}`))
	if pluginErr := pluginErrorFrom(t, err); pluginErr.HTTPStatus != http.StatusNotFound || pluginErr.Code != "model_not_found" {
		t.Fatalf("unknown model error = %#v", pluginErr)
	}
	if calls.Load() != 0 {
		t.Fatal("unknown model must not reach upstream")
	}

	empty := NewPlugin(nil)
	_, err = empty.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	if pluginErr := pluginErrorFrom(t, err); pluginErr.HTTPStatus != http.StatusServiceUnavailable || pluginErr.Code != "not_configured" {
		t.Fatalf("not configured error = %#v", pluginErr)
	}

	insecureCfg := DefaultConfig()
	insecureCfg.BaseURL = "http://example.com"
	insecureCfg.APIKey = "secret-api-key"
	insecure := configuredPlugin(t, insecureCfg, nil)
	_, err = insecure.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	if pluginErr := pluginErrorFrom(t, err); pluginErr.HTTPStatus != http.StatusServiceUnavailable {
		t.Fatalf("insecure base_url error = %#v", pluginErr)
	}
}

type streamRecorder struct {
	mu        sync.Mutex
	emits     [][]byte
	closeReq  map[string]any
	closed    chan struct{}
	closeOnce sync.Once
}

func newStreamRecorder() *streamRecorder {
	return &streamRecorder{closed: make(chan struct{})}
}

func (r *streamRecorder) call(method string, payload []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodHostStreamEmit:
		var req struct {
			StreamID string `json:"stream_id"`
			Payload  []byte `json:"payload"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		r.mu.Lock()
		r.emits = append(r.emits, append([]byte(nil), req.Payload...))
		r.mu.Unlock()
	case pluginabi.MethodHostStreamClose:
		var req map[string]any
		_ = json.Unmarshal(payload, &req)
		r.mu.Lock()
		r.closeReq = req
		r.mu.Unlock()
		r.closeOnce.Do(func() { close(r.closed) })
	}
	return []byte(`{"ok":true}`), nil
}

func (r *streamRecorder) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-r.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("stream did not close")
	}
}

func (r *streamRecorder) streamText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var builder strings.Builder
	for _, chunk := range r.emits {
		builder.Write(chunk)
	}
	return builder.String()
}

func TestExecuteStreamSuccess(t *testing.T) {
	var (
		mu        sync.Mutex
		gotPath   string
		gotAuth   string
		gotAccept string
		gotBody   map[string]any
		calls     int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		mu.Lock()
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotBody = decoded
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Request-Id", "stream-req-1")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			"data: {\"id\":\"chatcmpl-1\",\"model\":\"hy4-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"你\"},\"finish_reason\":null}]}\n\n",
			"data: {\"id\":\"chatcmpl-1\",\"model\":\"hy4-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"好\"},\"finish_reason\":\"stop\"}]}\n\n",
			"data: {\"id\":\"chatcmpl-1\",\"model\":\"hy4-flash\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n",
			"data: [DONE]\n\n",
		}
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, chunk)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	recorder := newStreamRecorder()
	p := configuredPlugin(t, cfg, recorder.call)
	payload := `{"model":"cloudbase/hy4-flash","messages":[{"role":"user","content":"hi"}],"stream":false,"stream_options":{"include_usage":true}}`
	result, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4-flash", payload))
	if err != nil {
		t.Fatalf("execute stream: %v", err)
	}
	response, ok := result.(rpcExecutorStreamResponse)
	if !ok {
		t.Fatalf("stream response type = %T", result)
	}
	if response.Headers.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q", response.Headers.Get("Content-Type"))
	}
	if response.Headers.Get("X-Request-Id") != "stream-req-1" {
		t.Fatalf("X-Request-Id = %q", response.Headers.Get("X-Request-Id"))
	}
	recorder.waitClosed(t)

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 || gotPath != "/v1/ai/cloudbase/chat/completions" || gotAuth != "Bearer secret-api-key" || gotAccept != "text/event-stream" {
		t.Fatalf("observed request = calls %d path %q auth %q accept %q", calls, gotPath, gotAuth, gotAccept)
	}
	if gotBody["model"] != "hy4-flash" || gotBody["stream"] != true {
		t.Fatalf("upstream body = %#v", gotBody)
	}
	if gotBody["stream_options"] == nil {
		t.Fatal("stream_options should be preserved for streaming requests")
	}
	text := recorder.streamText()
	if strings.Contains(text, "cloudbase/hy4-flash") {
		t.Fatalf("exposed model leaked into SSE response: %q", text)
	}
	if !strings.Contains(text, `"model":"hy4-flash"`) {
		t.Fatalf("base response model missing: %q", text)
	}
	if !strings.Contains(text, "data: [DONE]\n\n") {
		t.Fatalf("DONE terminator missing: %q", text)
	}
	recorder.mu.Lock()
	closeReq := recorder.closeReq
	recorder.mu.Unlock()
	if closeReq == nil {
		t.Fatal("missing stream close callback")
	}
	if _, hasError := closeReq["error"]; hasError {
		t.Fatalf("unexpected stream error: %#v", closeReq)
	}
	snap := p.stats.snapshot()
	if snap.Requests != 1 || snap.Successes != 1 || snap.Failures != 0 || snap.TotalTokens != 7 || snap.PromptTokens != 5 || snap.CompletionTokens != 2 {
		t.Fatalf("stream stats = %#v", snap)
	}
}

func TestExecuteStreamIncompleteAndSSEError(t *testing.T) {
	t.Run("incomplete stream", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"hy4-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"},\"finish_reason\":null}]}\n\n")
		}))
		defer server.Close()
		cfg := DefaultConfig()
		cfg.BaseURL = server.URL
		cfg.APIKey = "secret-api-key"
		recorder := newStreamRecorder()
		p := configuredPlugin(t, cfg, recorder.call)
		if _, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4-flash", `{"messages":[]}`)); err != nil {
			t.Fatalf("execute stream: %v", err)
		}
		recorder.waitClosed(t)
		recorder.mu.Lock()
		closeReq := recorder.closeReq
		recorder.mu.Unlock()
		detail, _ := closeReq["error_detail"].(map[string]any)
		if closeReq["error"] == nil || detail["code"] != "upstream_stream" {
			t.Fatalf("close request = %#v", closeReq)
		}
		if snap := p.stats.snapshot(); snap.Failures != 1 || snap.Successes != 0 {
			t.Fatalf("stats = %#v", snap)
		}
	})

	t.Run("SSE error event", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"quota exhausted\",\"code\":\"rate_limit_exceeded\"}}\n\n")
		}))
		defer server.Close()
		cfg := DefaultConfig()
		cfg.BaseURL = server.URL
		cfg.APIKey = "secret-api-key"
		recorder := newStreamRecorder()
		p := configuredPlugin(t, cfg, recorder.call)
		if _, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4-flash", `{"messages":[]}`)); err != nil {
			t.Fatalf("execute stream: %v", err)
		}
		recorder.waitClosed(t)
		recorder.mu.Lock()
		closeReq := recorder.closeReq
		recorder.mu.Unlock()
		detail, _ := closeReq["error_detail"].(map[string]any)
		if detail["code"] != "rate_limit_exceeded" || detail["http_status"] != float64(http.StatusTooManyRequests) {
			t.Fatalf("close detail = %#v", detail)
		}
	})
}

func TestChannelNotAllowedIsNonRetryable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"code":"AI_CHANNEL_NOT_ALLOWED","message":"小程序成长计划仅支持小程序 SDK 和云开发 SDK 调用"},"requestId":"req-channel-1"}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4-flash", `{"model":"cloudbase/hy4-flash","messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if pluginErr.HTTPStatus != http.StatusUnprocessableEntity || pluginErr.Code != "AI_CHANNEL_NOT_ALLOWED" || pluginErr.Retryable {
		t.Fatalf("error = %#v", pluginErr)
	}
	if !strings.Contains(pluginErr.Message, "仅允许小程序 SDK") || !strings.Contains(pluginErr.Message, "req-channel-1") {
		t.Fatalf("policy hint/request id missing: %q", pluginErr.Message)
	}
}

func TestExecuteStreamJSONError200(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"code":"AI_MODEL_NOT_SUPPORTED","message":"model disabled"}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	recorder := newStreamRecorder()
	p := configuredPlugin(t, cfg, recorder.call)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if pluginErr.HTTPStatus != http.StatusForbidden || pluginErr.Code != "AI_MODEL_NOT_SUPPORTED" {
		t.Fatalf("error = %#v", pluginErr)
	}
	select {
	case <-recorder.closed:
		t.Fatal("stream callbacks must not run for a rejected non-SSE response")
	default:
	}
	if snap := p.stats.snapshot(); snap.Failures != 1 {
		t.Fatalf("stats = %#v", snap)
	}
}

func TestExecuteRedactsAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"bad token %s","code":"invalid_api_key"}}`, "access-token-secret")
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.AccessToken = "access-token-secret"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if strings.Contains(pluginErr.Message, "access-token-secret") {
		t.Fatalf("access token leaked: %q", pluginErr.Message)
	}
}

func TestExecuteRedactsBothConfiguredCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"bad api-key-and-access and access-token-secret","code":"invalid_api_key"}}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "api-key-and-access"
	cfg.AccessToken = "access-token-secret"
	p := configuredPlugin(t, cfg, nil)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if strings.Contains(pluginErr.Message, "api-key-and-access") || strings.Contains(pluginErr.Message, "access-token-secret") {
		t.Fatalf("one of the configured credentials leaked: %q", pluginErr.Message)
	}
	if strings.Count(pluginErr.Message, "[REDACTED]") < 2 {
		t.Fatalf("expected both credentials redacted, got %q", pluginErr.Message)
	}
}

func TestExecuteStreamRejectsNonSSESuccessBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"index":0,"message":{"content":"plain"}}]}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	recorder := newStreamRecorder()
	p := configuredPlugin(t, cfg, recorder.call)
	_, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4", `{"messages":[]}`))
	pluginErr := pluginErrorFrom(t, err)
	if pluginErr.Code != "upstream_invalid_response" || pluginErr.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("error = %#v", pluginErr)
	}
	select {
	case <-recorder.closed:
		t.Fatal("stream callbacks must not run for a non-SSE response")
	default:
	}
}

func TestShutdownDrainsActiveStream(t *testing.T) {
	serverDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(serverDone)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"id\":\"c1\",\"model\":\"hy4\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"x\"},\"finish_reason\":null}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	emitStarted := make(chan struct{})
	releaseEmit := make(chan struct{})
	var emitOnce sync.Once
	var closeCalled atomic.Bool
	hostCall := func(method string, payload []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostStreamEmit:
			emitOnce.Do(func() {
				close(emitStarted)
				<-releaseEmit
			})
		case pluginabi.MethodHostStreamClose:
			closeCalled.Store(true)
		}
		return []byte(`{"ok":true}`), nil
	}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, hostCall)
	if _, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/hy4", `{"messages":[]}`)); err != nil {
		t.Fatalf("execute stream: %v", err)
	}
	select {
	case <-emitStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("stream emit did not start")
	}
	shutdownDone := make(chan struct{})
	go func() {
		_, _ = p.HandleMethod(pluginabi.MethodPluginShutdown, nil)
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
		t.Fatal("shutdown returned while a stream goroutine was still in a host callback")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseEmit)
	select {
	case <-shutdownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not finish after stream drained")
	}
	if !closeCalled.Load() {
		t.Fatal("stream close callback was not delivered before shutdown returned")
	}
	select {
	case <-serverDone:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not canceled by shutdown")
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("7"); got != 7 {
		t.Fatalf("parseRetryAfter(7) = %d", got)
	}
	if got := parseRetryAfter("garbage"); got != 0 {
		t.Fatalf("parseRetryAfter(garbage) = %d", got)
	}
	httpDate := time.Now().Add(15 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(httpDate); got < 5 || got > 15 {
		t.Fatalf("parseRetryAfter(HTTP date) = %d", got)
	}
}

func TestExecute429003FastBackoffRecovers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"429003","message":"TPM limit 10000000"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-ok","object":"chat.completion","model":"deepseek-v4.1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`)
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	var waits []time.Duration
	p.backoffWaitFn = func(_ context.Context, wait time.Duration, _ int) bool {
		waits = append(waits, wait)
		return true
	}

	result, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/deepseek-v4.1-flash", `{"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("expected recovery, got err: %v", err)
	}
	resp := result.(pluginapi.ExecutorResponse)
	if !strings.Contains(string(resp.Payload), "recovered") {
		t.Fatalf("unexpected payload: %s", resp.Payload)
	}
	if calls.Load() != 3 || len(waits) != 2 {
		t.Fatalf("calls=%d waits=%v, want 3 calls and 2 waits", calls.Load(), waits)
	}
	if waits[0] < 600*time.Millisecond || waits[0] > 820*time.Millisecond {
		t.Fatalf("wait[0] = %v, out of jittered range", waits[0])
	}
	if waits[1] < 1200*time.Millisecond || waits[1] > 1630*time.Millisecond {
		t.Fatalf("wait[1] = %v, out of jittered range", waits[1])
	}
}

func TestExecute429003FastBackoffExhausted(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":"429003","message":"TPM limit 10000000"}}`)
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, nil)
	var waits []time.Duration
	p.backoffWaitFn = func(_ context.Context, wait time.Duration, _ int) bool {
		waits = append(waits, wait)
		return true
	}

	_, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/deepseek-v4.1-flash", `{"messages":[{"role":"user","content":"hi"}]}`))
	pluginErr := pluginErrorFrom(t, err)
	if calls.Load() != maxSharedPoolAttempts || len(waits) != maxSharedPoolAttempts-1 {
		t.Fatalf("calls=%d waits=%d, want %d/%d", calls.Load(), len(waits), maxSharedPoolAttempts, maxSharedPoolAttempts-1)
	}
	if pluginErr.HTTPStatus != http.StatusTooManyRequests || pluginErr.RetryAfterSeconds != 3 || !strings.Contains(pluginErr.Message, "upstream_retry_after=60s") {
		t.Fatalf("unexpected error: %#v", pluginErr)
	}
}

func TestExecuteStream429003BackoffRecovers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"429003","message":"TPM limit 10000000"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	done := make(chan struct{})
	hostCall := func(method string, _ []byte) ([]byte, error) {
		if method == pluginabi.MethodHostStreamClose {
			close(done)
		}
		return []byte(`{"ok":true}`), nil
	}
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.APIKey = "secret-api-key"
	p := configuredPlugin(t, cfg, hostCall)
	p.backoffWaitFn = func(_ context.Context, _ time.Duration, _ int) bool { return true }

	if _, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, executeRequest(t, true, "cloudbase/deepseek-v4.1-flash", `{"messages":[{"role":"user","content":"hi"}]}`)); err != nil {
		t.Fatalf("expected stream recovery, got err: %v", err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not close")
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d, want 2", calls.Load())
	}
}

func TestExecuteDoesNotRetryNonBurstErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"timeout 504", http.StatusGatewayTimeout, `{"error":{"code":"ESOCKETTIMEDOUT","message":"timeout"}}`},
		{"policy 403", http.StatusForbidden, `{"error":{"code":"AI_CHANNEL_NOT_ALLOWED","message":"denied"}}`},
		{"quota exhausted", http.StatusTooManyRequests, `{"error":{"code":"EXCEED_TOKEN_QUOTA_LIMIT","message":"no quota"}}`},
		{"upstream 502", http.StatusBadGateway, `{"error":{"code":"upstream_error","message":"boom"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			cfg := DefaultConfig()
			cfg.BaseURL = server.URL
			cfg.APIKey = "secret-api-key"
			p := configuredPlugin(t, cfg, nil)
			p.backoffWaitFn = func(_ context.Context, _ time.Duration, _ int) bool {
				t.Fatal("should not back off for non-burst error")
				return false
			}
			if _, err := p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequest(t, false, "cloudbase/deepseek-v4.1-flash", `{"messages":[{"role":"user","content":"hi"}]}`)); err == nil {
				t.Fatal("expected error")
			}
			if calls.Load() != 1 {
				t.Fatalf("calls=%d, want 1", calls.Load())
			}
		})
	}
}
