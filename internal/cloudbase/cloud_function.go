package cloudbase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func prepareFunctionEvent(reqBody, original []byte, upstreamModel string) ([]byte, error) {
	raw := reqBody
	if len(raw) == 0 {
		raw = original
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("empty request payload")
	}
	var source map[string]json.RawMessage
	if err := json.Unmarshal(raw, &source); err != nil || source == nil {
		return nil, errors.New("expected a Chat Completions JSON object")
	}
	rawMessages, ok := source["messages"]
	if !ok || len(bytes.TrimSpace(rawMessages)) == 0 {
		return nil, errors.New("messages are required for CloudBase aiProxy")
	}
	var parsedMessages []any
	if err := json.Unmarshal(rawMessages, &parsedMessages); err != nil || len(parsedMessages) == 0 {
		return nil, errors.New("messages must be a non-empty array")
	}
	for _, item := range parsedMessages {
		message, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := message["role"].(string); strings.EqualFold(strings.TrimSpace(role), "developer") {
			message["role"] = "system"
		}
	}
	event := map[string]any{
		"action":   "chat",
		"model":    upstreamModel,
		"messages": parsedMessages,
	}
	copyRaw := func(destination, sourceKey string) {
		value, ok := source[sourceKey]
		if !ok || len(bytes.TrimSpace(value)) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return
		}
		event[destination] = json.RawMessage(value)
	}
	copyRaw("reasoning_effort", "reasoning_effort")
	copyRaw("thinking", "thinking")
	copyRaw("temperature", "temperature")
	copyRaw("topP", "top_p")
	if _, ok := source["max_completion_tokens"]; ok {
		copyRaw("maxTokens", "max_completion_tokens")
	} else {
		copyRaw("maxTokens", "max_tokens")
	}
	copyRaw("tools", "tools")
	copyRaw("toolChoice", "tool_choice")
	return json.Marshal(event)
}

func newCloudBaseFunctionTC3Request(ctx context.Context, endpoint string, credential oauthCredential, payload []byte, now time.Time) (*http.Request, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("invalid CloudBase function endpoint")
	}
	host := strings.ToLower(parsed.Host)
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	contentType := "application/json"
	timestamp := now.Unix()
	utcDate := now.UTC().Format("2006-01-02")
	signedHeaders := "content-type;host;x-tc-action"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\nx-tc-action:\n"
	canonicalRequest := "POST\n" + path + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(payload)
	scope := utcDate + "/" + tcbAPIService + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+credential.SecretKey), []byte(utcDate))
	secretService := hmacSHA256(secretDate, []byte(tcbAPIService))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := fmt.Sprintf("%x", hmacSHA256(secretSigning, []byte(stringToSign)))
	authorization := "TC3-HMAC-SHA256 Credential=" + credential.SecretID + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature + ", Timestamp=" + strconv.FormatInt(timestamp, 10)
	if token := strings.TrimSpace(credential.Token); token != "" {
		authorization += ", Token=" + token
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Type", contentType)
	return req, nil
}

// newCloudBaseHTTPServiceTC3Request 为 CloudBase HTTP 访问服务路由（*.app.tcloudbase.com）
// 生成 TC3-HMAC-SHA256 签名；与 /v1/functions 事件函数不同，该网关仅签署 content-type;host。
func newCloudBaseHTTPServiceTC3Request(ctx context.Context, endpoint string, credential oauthCredential, payload []byte, now time.Time) (*http.Request, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()))) {
		return nil, fmt.Errorf("invalid CloudBase stream function endpoint")
	}
	host := strings.ToLower(parsed.Host)
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	contentType := "application/json"
	timestamp := now.Unix()
	utcDate := now.UTC().Format("2006-01-02")
	signedHeaders := "content-type;host"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\n"
	canonicalRequest := "POST\n" + path + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(payload)
	scope := utcDate + "/" + tcbAPIService + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+credential.SecretKey), []byte(utcDate))
	secretService := hmacSHA256(secretDate, []byte(tcbAPIService))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := fmt.Sprintf("%x", hmacSHA256(secretSigning, []byte(stringToSign)))
	authorization := "TC3-HMAC-SHA256 Credential=" + credential.SecretID + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature + ", Timestamp=" + strconv.FormatInt(timestamp, 10)
	if token := strings.TrimSpace(credential.Token); token != "" {
		authorization += ", Token=" + token
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.Header.Set("Authorization", authorization)
	req.Header.Set("Content-Type", contentType)
	return req, nil
}

func (p *Plugin) openStreamFunctionUpstream(req pluginapi.ExecutorRequest, model catalogModel, cfg Config, credential oauthCredential, stream bool) (*http.Response, context.CancelFunc, error) {
	endpoint, err := cfg.StreamEndpoint()
	if err != nil || endpoint == "" {
		msg := "stream_function_url is empty"
		if err != nil {
			msg = err.Error()
		}
		return nil, nil, pluginabi.NewError("not_configured", "CloudBase aiProxyStream 地址配置无效: "+msg, http.StatusServiceUnavailable)
	}
	body, err := prepareRequestBody(req, model.UpstreamID, stream)
	if err != nil {
		return nil, nil, pluginabi.NewError("invalid_request", err.Error(), http.StatusBadRequest)
	}
	httpReq, err := newCloudBaseHTTPServiceTC3Request(p.ctx, endpoint, credential, body, p.now())
	if err != nil {
		return nil, nil, pluginabi.NewError("invalid_request", "Unable to build CloudBase aiProxyStream request", http.StatusBadRequest)
	}
	httpReq.Header.Set("Accept-Encoding", "identity")
	httpReq.Header.Set("User-Agent", "cpa-plugin-cloudbase-ai/"+Version)
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	timeoutSeconds := cfg.RequestTimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = defaultTimeoutSeconds
	}
	ctx, cancel := context.WithTimeout(httpReq.Context(), time.Duration(timeoutSeconds)*time.Second)
	httpReq = httpReq.WithContext(ctx)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		cancel()
		status := http.StatusBadGateway
		code := "upstream_transport"
		message := "Unable to reach CloudBase aiProxyStream function"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "upstream_timeout"
			message = "CloudBase aiProxyStream request timed out"
		}
		if detail := scrubSecrets(err.Error(), cfg); detail != "" {
			message += ": " + detail
		}
		return nil, nil, pluginabi.NewError(code, truncateText(message, maxMessageRunes), status)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		resp.Body.Close()
		cancel()
		return nil, nil, errorFromHTTPResponse(resp.StatusCode, resp.Header, detail, cfg)
	}
	if stream {
		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		if !strings.Contains(contentType, "text/event-stream") {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
			resp.Body.Close()
			cancel()
			if embedded := extractEmbeddedError(data, resp.Header, cfg); embedded != nil {
				return nil, nil, embedded
			}
			return nil, nil, pluginabi.NewError("upstream_invalid_response", "CloudBase aiProxyStream did not return text/event-stream", http.StatusBadGateway)
		}
	}
	return resp, cancel, nil
}

func (p *Plugin) openFunctionUpstream(req pluginapi.ExecutorRequest, model catalogModel, cfg Config, credential oauthCredential, stream bool) (*http.Response, context.CancelFunc, error) {
	endpoint, err := cfg.FunctionEndpoint()
	if err != nil {
		return nil, nil, pluginabi.NewError("not_configured", "CloudBase aiProxy 函数配置无效: "+err.Error(), http.StatusServiceUnavailable)
	}
	body, err := prepareFunctionEvent(req.Payload, req.OriginalRequest, model.UpstreamID)
	if err != nil {
		return nil, nil, pluginabi.NewError("invalid_request", err.Error(), http.StatusBadRequest)
	}
	httpReq, err := newCloudBaseFunctionTC3Request(p.ctx, endpoint, credential, body, p.now())
	if err != nil {
		return nil, nil, pluginabi.NewError("invalid_request", "Unable to build CloudBase aiProxy request", http.StatusBadRequest)
	}
	httpReq.Header.Set("Accept-Encoding", "identity")
	httpReq.Header.Set("User-Agent", "cpa-plugin-cloudbase-ai/"+Version)
	httpReq.Header.Set("Accept", "application/json")
	timeoutSeconds := cfg.RequestTimeoutSeconds
	if timeoutSeconds <= 0 {
		timeoutSeconds = defaultTimeoutSeconds
	}
	ctx, cancel := context.WithTimeout(httpReq.Context(), time.Duration(timeoutSeconds)*time.Second)
	httpReq = httpReq.WithContext(ctx)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		cancel()
		status := http.StatusBadGateway
		code := "upstream_transport"
		message := "Unable to reach CloudBase aiProxy function"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "upstream_timeout"
			message = "CloudBase aiProxy request timed out"
		}
		if detail := scrubSecrets(err.Error(), cfg); detail != "" {
			message += ": " + detail
		}
		return nil, nil, pluginabi.NewError(code, truncateText(message, maxMessageRunes), status)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		resp.Body.Close()
		cancel()
		return nil, nil, errorFromHTTPResponse(resp.StatusCode, resp.Header, detail, cfg)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	resp.Body.Close()
	if err != nil {
		cancel()
		return nil, nil, pluginabi.NewError("upstream_response", "Unable to read CloudBase aiProxy response", http.StatusBadGateway)
	}
	if len(raw) > maxResponseBytes {
		cancel()
		return nil, nil, pluginabi.NewError("upstream_response", "CloudBase aiProxy response is too large", http.StatusBadGateway)
	}
	if pluginErr := validateCompletionBody(raw, cfg); pluginErr != nil {
		cancel()
		return nil, nil, pluginErr
	}
	headers := resp.Header.Clone()
	if stream {
		sse, err := synthesizeSSEFromCompletion(raw, model.UpstreamID)
		if err != nil {
			cancel()
			return nil, nil, pluginabi.NewError("upstream_invalid_response", "CloudBase aiProxy returned an invalid completion", http.StatusBadGateway)
		}
		raw = sse
		headers.Set("Content-Type", "text/event-stream; charset=utf-8")
		headers.Set("Cache-Control", "no-cache")
	} else {
		headers.Set("Content-Type", "application/json")
	}
	cancel()
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     headers,
		Body:       io.NopCloser(bytes.NewReader(raw)),
		Request:    resp.Request,
	}, func() {}, nil
}

func synthesizeSSEFromCompletion(payload []byte, echoModel string) ([]byte, error) {
	var completion struct {
		ID      string `json:"id"`
		Created int64  `json:"created"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          json.RawMessage  `json:"content"`
				ReasoningContent string           `json:"reasoning_content"`
				ToolCalls        []map[string]any `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &completion); err != nil || len(completion.Choices) == 0 {
		return nil, errors.New("completion missing choices")
	}
	if completion.ID == "" {
		completion.ID = "chatcmpl-cloudbase"
	}
	if completion.Created == 0 {
		completion.Created = time.Now().Unix()
	}
	if echoModel == "" {
		echoModel = completion.Model
	}
	content := ""
	if raw := bytes.TrimSpace(completion.Choices[0].Message.Content); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		_ = json.Unmarshal(raw, &content)
	}
	finishReason := completion.Choices[0].FinishReason
	if finishReason == "" {
		finishReason = "stop"
	}
	var output bytes.Buffer
	send := func(delta any, finish any, usage json.RawMessage) error {
		frame := map[string]any{
			"id": completion.ID, "object": "chat.completion.chunk", "created": completion.Created, "model": echoModel,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
		if raw := bytes.TrimSpace(usage); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			frame["usage"] = json.RawMessage(raw)
		}
		encoded, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		output.WriteString("data: ")
		output.Write(encoded)
		output.WriteString("\n\n")
		return nil
	}
	if err := send(map[string]any{"role": "assistant", "content": ""}, nil, nil); err != nil {
		return nil, err
	}
	for _, piece := range splitRunes(completion.Choices[0].Message.ReasoningContent, 200) {
		if err := send(map[string]any{"reasoning_content": piece}, nil, nil); err != nil {
			return nil, err
		}
	}
	for _, piece := range splitRunes(content, 200) {
		if err := send(map[string]any{"content": piece}, nil, nil); err != nil {
			return nil, err
		}
	}
	for index, call := range completion.Choices[0].Message.ToolCalls {
		deltaCall := make(map[string]any, len(call)+1)
		for key, value := range call {
			deltaCall[key] = value
		}
		deltaCall["index"] = index
		if err := send(map[string]any{"tool_calls": []any{deltaCall}}, nil, nil); err != nil {
			return nil, err
		}
	}
	if err := send(map[string]any{}, finishReason, completion.Usage); err != nil {
		return nil, err
	}
	output.WriteString("data: [DONE]\n\n")
	return output.Bytes(), nil
}

func splitRunes(value string, limit int) []string {
	if value == "" || limit <= 0 {
		return nil
	}
	runes := []rune(value)
	parts := make([]string, 0, (len(runes)+limit-1)/limit)
	for len(runes) > 0 {
		size := limit
		if len(runes) < size {
			size = len(runes)
		}
		parts = append(parts, string(runes[:size]))
		runes = runes[size:]
	}
	return parts
}
