package cloudbase

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func TestPrepareFunctionEvent(t *testing.T) {
	payload := []byte(`{"model":"cloudbase/hy4-flash","stream":true,"messages":[{"role":"developer","content":"be brief"},{"role":"user","content":"ping"}],"top_p":0.5,"max_completion_tokens":128,"max_tokens":64,"reasoning_effort":"high","tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}],"tool_choice":"auto"}`)
	raw, err := prepareFunctionEvent(payload, nil, "hy4-flash")
	if err != nil {
		t.Fatalf("prepare function event: %v", err)
	}
	var event map[string]any
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	if event["action"] != "chat" || event["model"] != "hy4-flash" || event["topP"] != 0.5 || event["maxTokens"] != float64(128) || event["toolChoice"] != "auto" || event["reasoning_effort"] != "high" {
		t.Fatalf("event = %#v", event)
	}
	messages := event["messages"].([]any)
	if messages[0].(map[string]any)["role"] != "system" {
		t.Fatalf("developer role was not normalized: %#v", messages[0])
	}
	if _, ok := event["stream"]; ok {
		t.Fatalf("function event must not include stream: %#v", event)
	}
}

func TestFunctionTC3RequestHeaders(t *testing.T) {
	now := time.Unix(1765771200, 0).UTC()
	cred := oauthTestCredential(now)
	req, err := newCloudBaseFunctionTC3Request(context.Background(), "https://prod-oauth-test.api.tcloudbasegateway.com/v1/functions/aiProxy", cred, []byte(`{"action":"ping"}`), now)
	if err != nil {
		t.Fatalf("new function request: %v", err)
	}
	auth := req.Header.Get("Authorization")
	const want = "TC3-HMAC-SHA256 Credential=AKIDoauthTest/2025-12-15/tcb/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=e8dd9c52749c62cc63e8f43f35b724b385bf1de6c5a7b819141d08836e3fbd45, Timestamp=1765771200, Token=session-token-oauth-test"
	if auth != want {
		t.Fatalf("Authorization = %q, want %q", auth, want)
	}
	if req.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", req.Header.Get("Content-Type"))
	}
}

func TestFunctionUpstreamNonStreamAndStream(t *testing.T) {
	completion := `{"id":"cmpl-fn","object":"chat.completion","created":1765771200,"model":"hy4-flash","choices":[{"index":0,"message":{"role":"assistant","content":"hello world","reasoning_content":"thinking"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/functions/aiProxy" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, ", Timestamp=") || !strings.Contains(auth, ", Token=session-token-oauth-test") {
			t.Fatalf("Authorization = %q", auth)
		}
		body, _ := io.ReadAll(r.Body)
		var event map[string]any
		if err := json.Unmarshal(body, &event); err != nil || event["action"] != "chat" || event["model"] != "hy4-flash" {
			t.Fatalf("event body = %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-function-1")
		_, _ = io.WriteString(w, completion)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.EnvID = "prod-oauth-test"
	cfg.BaseURL = server.URL
	cfg.AllowCustomBaseURL = true
	cfg.FunctionName = "aiProxy"
	cfg.RequestTimeoutSeconds = 30
	model := catalogModel{ExposedID: "cloudbase/hy4-flash", UpstreamID: "hy4-flash"}
	req := pluginapi.ExecutorRequest{Payload: []byte(`{"model":"cloudbase/hy4-flash","messages":[{"role":"user","content":"ping"}]}`)}
	cred := oauthTestCredential(time.Now())
	p := NewPlugin(nil)
	resp, cancel, err := p.openUpstream(req, model, cfg, &cred, false)
	if err != nil {
		t.Fatalf("open non-stream function: %v", err)
	}
	defer cancel()
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "hello world") || resp.Header.Get("X-Request-Id") != "req-function-1" {
		t.Fatalf("response = %s headers=%#v", body, resp.Header)
	}
	resp, cancel, err = p.openUpstream(req, model, cfg, &cred, true)
	if err != nil {
		t.Fatalf("open stream function: %v", err)
	}
	defer cancel()
	stream, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	text := string(stream)
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") || !strings.Contains(text, "hello world") || !strings.Contains(text, "thinking") || !strings.Contains(text, "data: [DONE]") {
		t.Fatalf("synthesized SSE = %s headers=%#v", text, resp.Header)
	}
}
