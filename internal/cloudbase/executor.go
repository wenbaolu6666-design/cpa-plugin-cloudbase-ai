package cloudbase

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

const (
	maxResponseBytes      = 32 << 20
	maxErrorBytes         = 64 << 10
	maxMessageRunes       = 480
	maxSharedPoolAttempts = 5
)

var sharedPoolBackoffSchedule = []time.Duration{
	600 * time.Millisecond,
	1200 * time.Millisecond,
	2400 * time.Millisecond,
	4800 * time.Millisecond,
}

type executionRequest struct {
	pluginapi.ExecutorRequest
	StreamID       string `json:"stream_id,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type tokenUsage struct {
	Prompt     int64
	Completion int64
	Total      int64
}

func (u tokenUsage) hasAny() bool {
	return u.Prompt != 0 || u.Completion != 0 || u.Total != 0
}

func (p *Plugin) handleExecute(raw []byte) (any, error) {
	var req executionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, pluginabi.NewError("invalid_request", "invalid executor request: "+err.Error(), http.StatusBadRequest)
	}
	cfg := p.Config()
	model, ok := resolveUpstreamModel(req.Model, cfg)
	if !ok || p.isExcludedModel(model) {
		err := pluginabi.NewError("model_not_found", "unknown or excluded CloudBase AI model: "+strings.TrimSpace(req.Model), http.StatusNotFound)
		p.stats.recordFailure(req.Model, err.Message, p.now())
		return nil, err
	}
	cfg, oauthCred, err := p.resolveExecutionConfig(req.ExecutorRequest, cfg)
	if err != nil {
		pluginErr := ensurePluginError(err, cfg)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	resp, cancel, err := p.openUpstreamWithLimitBackoff(req.ExecutorRequest, model, cfg, oauthCred, false)
	if err != nil {
		pluginErr := ensurePluginError(err, cfg)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	defer cancel()
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		pluginErr := pluginabi.NewError("upstream_response", "Unable to read CloudBase AI response", http.StatusBadGateway)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	if len(body) > maxResponseBytes {
		pluginErr := pluginabi.NewError("upstream_response", "CloudBase AI response is too large", http.StatusBadGateway)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	if pluginErr := validateCompletionBody(body, cfg); pluginErr != nil {
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	usage := extractUsageFromPayload(body)
	body = normalizeResponseModel(body, model.UpstreamID)
	p.stats.recordSuccess(model.ExposedID, usage.Prompt, usage.Completion, usage.Total, p.now())
	return pluginapi.ExecutorResponse{
		Payload: body,
		Headers: responseHeaders(resp.Header, false),
	}, nil
}

func (p *Plugin) handleExecuteStream(raw []byte) (any, error) {
	var req executionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, pluginabi.NewError("invalid_request", "invalid executor request: "+err.Error(), http.StatusBadRequest)
	}
	cfg := p.Config()
	model, ok := resolveUpstreamModel(req.Model, cfg)
	if !ok || p.isExcludedModel(model) {
		err := pluginabi.NewError("model_not_found", "unknown or excluded CloudBase AI model: "+strings.TrimSpace(req.Model), http.StatusNotFound)
		p.stats.recordFailure(req.Model, err.Message, p.now())
		return nil, err
	}
	if strings.TrimSpace(req.StreamID) == "" {
		err := pluginabi.NewError("invalid_request", "CPA did not provide a stream identifier", http.StatusBadRequest)
		p.stats.recordFailure(model.ExposedID, err.Message, p.now())
		return nil, err
	}
	cfg, oauthCred, err := p.resolveExecutionConfig(req.ExecutorRequest, cfg)
	if err != nil {
		pluginErr := ensurePluginError(err, cfg)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	resp, cancel, err := p.openUpstreamWithLimitBackoff(req.ExecutorRequest, model, cfg, oauthCred, true)
	if err != nil {
		pluginErr := ensurePluginError(err, cfg)
		p.stats.recordFailure(model.ExposedID, pluginErr.Message, p.now())
		return nil, pluginErr
	}
	streamID := strings.TrimSpace(req.StreamID)
	if !p.startTrackedStream(func() {
		p.forwardStream(resp.Body, cancel, streamID, model, cfg)
	}) {
		cancel()
		resp.Body.Close()
		err := pluginabi.NewError("plugin_quiesced", "CloudBase AI plugin is quiescing", http.StatusServiceUnavailable)
		p.stats.recordFailure(model.ExposedID, err.Message, p.now())
		return nil, err
	}
	return rpcExecutorStreamResponse{Headers: responseHeaders(resp.Header, true)}, nil
}

// openUpstreamWithLimitBackoff 仅针对 CloudBase 瞬时限流（如 429003 共享池 TPM 抖动、
// EXCEED_CONCURRENT_REQUEST_LIMIT 等）做快速有界指数退避+抖动，避免直接中断客户端；
// 绝不重试超时（504）、5xx、401/403、永久额度耗尽（EXCEED_TOKEN_QUOTA_LIMIT），也不傻等 Retry-After: 60。
func (p *Plugin) openUpstreamWithLimitBackoff(req pluginapi.ExecutorRequest, model catalogModel, cfg Config, oauthCred *oauthCredential, stream bool) (*http.Response, context.CancelFunc, error) {
	var lastErr error
	for attempt := 1; attempt <= maxSharedPoolAttempts; attempt++ {
		resp, cancel, err := p.openUpstream(req, model, cfg, oauthCred, stream)
		if err == nil {
			return resp, cancel, nil
		}
		lastErr = err
		var pluginErr *pluginabi.Error
		if !errors.As(err, &pluginErr) || !isRetryableCloudBaseBurstLimit(pluginErr) || attempt == maxSharedPoolAttempts {
			return nil, nil, err
		}
		base := sharedPoolBackoffSchedule[len(sharedPoolBackoffSchedule)-1]
		if attempt-1 < len(sharedPoolBackoffSchedule) {
			base = sharedPoolBackoffSchedule[attempt-1]
		}
		// 仅使用有界快退避+0~35%随机抖动，避免多并发同时重发或被 429003 的 Retry-After: 60 拖死。
		jitter := time.Duration(rand.Int63n(int64(base*35/100) + 1))
		wait := base + jitter
		if p.backoffWaitFn != nil {
			if !p.backoffWaitFn(p.ctx, wait, attempt) {
				return nil, nil, err
			}
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-p.ctx.Done():
			timer.Stop()
			return nil, nil, err
		case <-timer.C:
		}
	}
	return nil, nil, lastErr
}

func isRetryableCloudBaseBurstLimit(err *pluginabi.Error) bool {
	if err == nil || !err.Retryable || err.HTTPStatus != http.StatusTooManyRequests {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(err.Code)) {
	case "429003", "429", "exceed_concurrent_request_limit", "exceed_rate_limit", "functions_exceed_resource_limit":
		return true
	default:
		return false
	}
}

func (p *Plugin) openUpstream(req pluginapi.ExecutorRequest, model catalogModel, cfg Config, oauthCred *oauthCredential, stream bool) (*http.Response, context.CancelFunc, error) {
	if oauthCred == nil && !cfg.Configured() {
		if _, err := cfg.CompletionEndpoint(); err != nil {
			return nil, nil, pluginabi.NewError("not_configured", "CloudBase AI 配置无效: "+err.Error(), http.StatusServiceUnavailable)
		}
		return nil, nil, pluginabi.NewError("not_configured", "CloudBase AI 尚未配置 api_key 或 access_token", http.StatusServiceUnavailable)
	}
	if oauthCred != nil && strings.TrimSpace(cfg.StreamFunctionURL) != "" {
		return p.openStreamFunctionUpstream(req, model, cfg, *oauthCred, stream)
	}
	if oauthCred != nil && strings.TrimSpace(cfg.FunctionName) != "" {
		return p.openFunctionUpstream(req, model, cfg, *oauthCred, stream)
	}
	endpoint, err := cfg.CompletionEndpoint()
	if err != nil {
		return nil, nil, pluginabi.NewError("not_configured", "CloudBase AI 网关配置无效: "+err.Error(), http.StatusServiceUnavailable)
	}
	body, err := prepareRequestBody(req, model.UpstreamID, stream)
	if err != nil {
		return nil, nil, pluginabi.NewError("invalid_request", err.Error(), http.StatusBadRequest)
	}
	var httpReq *http.Request
	if oauthCred != nil {
		httpReq, err = newCloudBaseGatewayTC3Request(p.ctx, endpoint, *oauthCred, body, p.now())
		if err != nil {
			return nil, nil, pluginabi.NewError("invalid_request", "Unable to build CloudBase AI request", http.StatusBadRequest)
		}
	} else {
		token, _ := cfg.Credential()
		httpReq, err = http.NewRequestWithContext(p.ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, nil, pluginabi.NewError("invalid_request", "Unable to build CloudBase AI request", http.StatusBadRequest)
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Content-Type", "application/json")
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
		message := "Unable to reach CloudBase AI gateway"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "upstream_timeout"
			message = "CloudBase AI request timed out"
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
			return nil, nil, pluginabi.NewError("upstream_invalid_response", "CloudBase AI streaming endpoint did not return text/event-stream", http.StatusBadGateway)
		}
	}
	return resp, cancel, nil
}

func prepareRequestBody(req pluginapi.ExecutorRequest, upstreamModel string, stream bool) ([]byte, error) {
	raw := req.Payload
	if len(raw) == 0 {
		raw = req.OriginalRequest
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("empty request payload")
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, errors.New("expected a Chat Completions JSON object")
	}
	body["model"], _ = json.Marshal(upstreamModel)
	if stream {
		body["stream"] = json.RawMessage("true")
	} else {
		body["stream"] = json.RawMessage("false")
		delete(body, "stream_options")
	}
	return json.Marshal(body)
}

func (p *Plugin) forwardStream(body io.ReadCloser, cancel context.CancelFunc, streamID string, model catalogModel, cfg Config) {
	defer cancel()
	defer body.Close()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), maxResponseBytes)
	var (
		event       bytes.Buffer
		usage       tokenUsage
		sawTerminal bool
		streamErr   *pluginabi.Error
		emitFailed  bool
		firstLine   = true
	)
	emitEvent := func() bool {
		if event.Len() == 0 {
			return true
		}
		processed, eventUsage, terminal, eventErr := processSSEEvent(event.Bytes(), model.UpstreamID, cfg)
		event.Reset()
		if eventErr != nil {
			streamErr = eventErr
			return false
		}
		if eventUsage.hasAny() {
			usage = eventUsage
		}
		if terminal {
			sawTerminal = true
		}
		if len(processed) > 0 && processed[len(processed)-1] != '\n' {
			processed = append(processed, '\n')
		}
		processed = append(processed, '\n')
		if err := p.emitStreamChunk(streamID, processed); err != nil {
			emitFailed = true
			streamErr = pluginabi.NewError("downstream_closed", "Downstream client closed the CloudBase AI stream", http.StatusBadGateway)
			return false
		}
		return true
	}

	for scanner.Scan() {
		line := scanner.Bytes()
		if firstLine {
			line = bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF})
			firstLine = false
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if len(bytes.TrimSpace(line)) == 0 {
			if !emitEvent() {
				break
			}
			continue
		}
		if event.Len()+len(line)+1 > maxResponseBytes {
			streamErr = pluginabi.NewError("upstream_stream", "CloudBase AI stream exceeded the maximum size", http.StatusBadGateway)
			break
		}
		event.Write(line)
		event.WriteByte('\n')
	}
	if streamErr == nil {
		if err := scanner.Err(); err != nil {
			streamErr = pluginabi.NewError("upstream_stream", "CloudBase AI stream was interrupted", http.StatusBadGateway)
		} else if event.Len() > 0 {
			if !emitEvent() {
				// emitEvent populated streamErr.
			}
		}
	}
	if streamErr == nil && !sawTerminal {
		streamErr = pluginabi.NewError("upstream_stream", "CloudBase AI stream ended before a terminal event", http.StatusBadGateway)
	}
	if emitFailed {
		_ = p.closeStream(streamID, streamErr)
		return
	}
	if streamErr != nil {
		p.stats.recordFailure(model.ExposedID, streamErr.Message, p.now())
		_ = p.closeStream(streamID, streamErr)
		return
	}
	p.stats.recordSuccess(model.ExposedID, usage.Prompt, usage.Completion, usage.Total, p.now())
	_ = p.closeStream(streamID, nil)
}

func processSSEEvent(raw []byte, upstreamModel string, cfg Config) ([]byte, tokenUsage, bool, *pluginabi.Error) {
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	outLines := make([]string, 0, len(lines))
	var (
		usage     tokenUsage
		terminal  bool
		eventName string
		dataText  strings.Builder
	)
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			outLines = append(outLines, line)
			continue
		}
		field = strings.ToLower(strings.TrimSpace(field))
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			eventName = strings.ToLower(strings.TrimSpace(value))
			outLines = append(outLines, line)
		case "data":
			payload := strings.TrimSpace(value)
			if dataText.Len() > 0 {
				dataText.WriteByte('\n')
			}
			dataText.WriteString(payload)
			if payload == "[DONE]" {
				terminal = true
				outLines = append(outLines, "data: [DONE]")
				continue
			}
			if len(payload) > 0 && payload[0] == '{' {
				var obj map[string]json.RawMessage
				if json.Unmarshal([]byte(payload), &obj) == nil && obj != nil {
					if pluginErr := embeddedErrorFromObject(obj, nil, cfg); pluginErr != nil {
						return nil, tokenUsage{}, false, pluginErr
					}
					if chunkUsage := usageFromObject(obj); chunkUsage.hasAny() {
						usage = chunkUsage
					}
					if terminalFromObject(obj) {
						terminal = true
					}
					if normalized, changed := normalizeModelInObject(obj, upstreamModel); changed {
						payload = string(normalized)
					}
				}
			}
			outLines = append(outLines, "data: "+payload)
		default:
			outLines = append(outLines, line)
		}
	}
	if eventName == "error" {
		message := strings.TrimSpace(dataText.String())
		if message == "" {
			message = "CloudBase AI returned an SSE error event"
		}
		text := truncateText(redactSecrets("CloudBase AI stream error: "+message, cfg), maxMessageRunes)
		return nil, tokenUsage{}, false, pluginabi.NewError("upstream_error", text, http.StatusBadGateway)
	}
	return []byte(strings.Join(outLines, "\n")), usage, terminal, nil
}

func responseHeaders(source http.Header, stream bool) http.Header {
	out := make(http.Header)
	if stream {
		out.Set("Content-Type", "text/event-stream")
		out.Set("Cache-Control", "no-cache")
		out.Set("Connection", "keep-alive")
	} else {
		contentType := source.Get("Content-Type")
		if contentType == "" {
			contentType = "application/json"
		}
		out.Set("Content-Type", contentType)
	}
	for _, name := range []string{"X-Request-Id", "Retry-After"} {
		if value := source.Get(name); value != "" {
			out.Set(name, value)
		}
	}
	return out
}

func normalizeResponseModel(payload []byte, model string) []byte {
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil || obj == nil {
		return payload
	}
	updated, changed := normalizeModelInObject(obj, model)
	if !changed {
		return payload
	}
	return updated
}

func normalizeModelInObject(obj map[string]json.RawMessage, model string) ([]byte, bool) {
	if model == "" || obj == nil {
		return nil, false
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, false
	}
	obj["model"] = encoded
	updated, err := json.Marshal(obj)
	if err != nil {
		return nil, false
	}
	return updated, true
}

func validateCompletionBody(body []byte, cfg Config) *pluginabi.Error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return pluginabi.NewError("upstream_invalid_response", "CloudBase AI returned a non-JSON response", http.StatusBadGateway)
	}
	if embedded := embeddedErrorFromObject(obj, nil, cfg); embedded != nil {
		return embedded
	}
	if _, hasChoices := obj["choices"]; !hasChoices {
		return pluginabi.NewError("upstream_invalid_response", "CloudBase AI response does not contain choices", http.StatusBadGateway)
	}
	return nil
}

func extractUsageFromPayload(payload []byte) tokenUsage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil {
		return tokenUsage{}
	}
	return usageFromObject(obj)
}

func usageFromObject(obj map[string]json.RawMessage) tokenUsage {
	rawUsage, ok := obj["usage"]
	if !ok || len(rawUsage) == 0 || bytes.Equal(bytes.TrimSpace(rawUsage), []byte("null")) {
		return tokenUsage{}
	}
	var usageObj struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
		InputTokens      int64 `json:"input_tokens"`
		OutputTokens     int64 `json:"output_tokens"`
	}
	if json.Unmarshal(rawUsage, &usageObj) != nil {
		return tokenUsage{}
	}
	usage := tokenUsage{
		Prompt:     firstNonZero(usageObj.PromptTokens, usageObj.InputTokens),
		Completion: firstNonZero(usageObj.CompletionTokens, usageObj.OutputTokens),
		Total:      usageObj.TotalTokens,
	}
	if usage.Total <= 0 {
		usage.Total = usage.Prompt + usage.Completion
	}
	return usage
}

func firstNonZero(values ...int64) int64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func terminalFromObject(obj map[string]json.RawMessage) bool {
	rawChoices, ok := obj["choices"]
	if !ok {
		return false
	}
	var choices []struct {
		FinishReason json.RawMessage `json:"finish_reason"`
	}
	if json.Unmarshal(rawChoices, &choices) != nil {
		return false
	}
	for _, choice := range choices {
		raw := strings.TrimSpace(string(choice.FinishReason))
		if raw != "" && raw != "null" && raw != `""` {
			return true
		}
	}
	return false
}

func extractEmbeddedError(payload []byte, header http.Header, cfg Config) *pluginabi.Error {
	var obj map[string]json.RawMessage
	if json.Unmarshal(payload, &obj) != nil || obj == nil {
		return nil
	}
	return embeddedErrorFromObject(obj, header, cfg)
}

func embeddedErrorFromObject(obj map[string]json.RawMessage, header http.Header, cfg Config) *pluginabi.Error {
	if len(obj) == 0 {
		return nil
	}
	var (
		code    string
		message string
		hasErr  bool
	)
	if rawErr, ok := obj["error"]; ok && len(rawErr) > 0 && !bytes.Equal(bytes.TrimSpace(rawErr), []byte("null")) {
		hasErr = true
		switch trimmed := bytes.TrimSpace(rawErr); {
		case len(trimmed) > 0 && trimmed[0] == '{':
			var nested struct {
				Code    any `json:"code"`
				Message any `json:"message"`
				Type    any `json:"type"`
			}
			if json.Unmarshal(trimmed, &nested) == nil {
				code = scalarString(nested.Code)
				if code == "" {
					code = scalarString(nested.Type)
				}
				message = scalarString(nested.Message)
			}
		default:
			var text string
			if json.Unmarshal(trimmed, &text) == nil {
				message = text
			}
		}
	}
	if rawCode, ok := obj["code"]; ok {
		code = firstNonEmptyText(code, scalarStringRaw(rawCode))
	}
	if rawMessage, ok := obj["message"]; ok {
		message = firstNonEmptyText(message, scalarStringRaw(rawMessage))
	}
	if !hasErr {
		if _, hasChoices := obj["choices"]; hasChoices {
			return nil
		}
		if code == "" {
			return nil
		}
	}
	if code == "" {
		code = "upstream_error"
	}
	if message == "" {
		message = "CloudBase AI returned an error"
	}
	status := statusForErrorCode(code, http.StatusBadGateway)
	requestID := firstNonEmptyText(scalarStringRaw(obj["requestId"]), scalarStringRaw(obj["request_id"]))
	if requestID == "" && header != nil {
		requestID = header.Get("X-Request-Id")
	}
	retryAfter := firstNonEmptyText(scalarStringRaw(obj["retry_after"]), scalarStringRaw(obj["retryAfter"]))
	if retryAfter == "" && header != nil {
		retryAfter = header.Get("Retry-After")
	}
	text := "CloudBase AI error (" + code + "): " + message
	if hint := errorHint(code); hint != "" {
		text += " — " + hint
	}
	if requestID != "" {
		text += " [request_id=" + requestID + "]"
	}
	text = truncateText(redactSecrets(text, cfg), maxMessageRunes)
	err := pluginabi.NewError(code, text, status)
	if status == http.StatusTooManyRequests || status >= 500 {
		err.Retryable = true
	}
	if seconds := parseRetryAfter(retryAfter); seconds > 0 {
		err.RetryAfterSeconds = capSharedPoolCooldown(code, seconds, &err.Message)
	}
	return err
}

func errorFromHTTPResponse(status int, header http.Header, body []byte, cfg Config) *pluginabi.Error {
	code, message, requestID := parseErrorDetails(body)
	if code == "" {
		switch {
		case status == http.StatusUnauthorized:
			code = "unauthorized"
		case status == http.StatusForbidden:
			code = "forbidden"
		case status == http.StatusNotFound:
			code = "not_found"
		case status == http.StatusTooManyRequests:
			code = "rate_limited"
		case status >= 400 && status < 500:
			code = "invalid_request"
		default:
			code = "upstream_error"
		}
	}
	if message == "" {
		message = http.StatusText(status)
	}
	if requestID == "" && header != nil {
		requestID = header.Get("X-Request-Id")
	}
	effectiveStatus := statusForErrorCode(code, status)
	if effectiveStatus < 400 || effectiveStatus > 599 {
		effectiveStatus = http.StatusBadGateway
	}
	text := fmt.Sprintf("CloudBase AI request failed (HTTP %d, %s): %s", status, code, redactSecrets(message, cfg))
	if hint := errorHint(code); hint != "" {
		text += " — " + hint
	}
	if requestID != "" {
		text += " [request_id=" + requestID + "]"
	}
	text = truncateText(redactSecrets(text, cfg), maxMessageRunes)
	err := pluginabi.NewError(code, text, effectiveStatus)
	if status == http.StatusTooManyRequests || status >= 500 {
		err.Retryable = true
	}
	if header != nil {
		if seconds := parseRetryAfter(header.Get("Retry-After")); seconds > 0 {
			err.RetryAfterSeconds = capSharedPoolCooldown(code, seconds, &err.Message)
		}
	}
	return err
}

// capSharedPoolCooldown prevents upstream 429003 (shared-pool TPM burst) Retry-After: 60
// from freezing the entire CloudBase account (including unthrottled hy4/hy4-flash models)
// for a full minute when recovery typically occurs within seconds.
func capSharedPoolCooldown(code string, seconds int, message *string) int {
	const maxSharedPoolCooldown = 3
	if strings.TrimSpace(code) == "429003" && seconds > maxSharedPoolCooldown {
		if message != nil && !strings.Contains(*message, "upstream_retry_after=") {
			*message = truncateText(*message+fmt.Sprintf(" [upstream_retry_after=%ds]", seconds), maxMessageRunes)
		}
		return maxSharedPoolCooldown
	}
	return seconds
}

func parseRetryAfter(value string) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds > 0 {
			return seconds
		}
		return 0
	}
	if when, err := http.ParseTime(value); err == nil {
		if seconds := int(time.Until(when).Seconds()); seconds > 0 {
			return seconds
		}
	}
	return 0
}

func parseErrorDetails(body []byte) (code, message, requestID string) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(body, &obj) != nil || obj == nil {
		return "", strings.Join(strings.Fields(string(body)), " "), ""
	}
	requestID = firstNonEmptyText(scalarStringRaw(obj["requestId"]), scalarStringRaw(obj["request_id"]), scalarStringRaw(obj["RequestId"]))
	if rawErr, ok := obj["error"]; ok && len(rawErr) > 0 && !bytes.Equal(bytes.TrimSpace(rawErr), []byte("null")) {
		var nested struct {
			Code    any `json:"code"`
			Message any `json:"message"`
			Type    any `json:"type"`
		}
		if json.Unmarshal(rawErr, &nested) == nil {
			code = scalarString(nested.Code)
			if code == "" {
				code = scalarString(nested.Type)
			}
			message = scalarString(nested.Message)
		} else {
			var text string
			if json.Unmarshal(rawErr, &text) == nil {
				message = text
			}
		}
	}
	code = firstNonEmptyText(code, scalarStringRaw(obj["code"]), scalarStringRaw(obj["Code"]))
	message = firstNonEmptyText(message, scalarStringRaw(obj["message"]), scalarStringRaw(obj["Message"]))
	return strings.TrimSpace(code), strings.TrimSpace(message), strings.TrimSpace(requestID)
}

func scalarStringRaw(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return scalarString(value)
}

func scalarString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func statusForErrorCode(code string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil && n >= 400 && n <= 599 {
		return n
	}
	if strings.Contains(strings.ToUpper(code), "TIMEOUT") || code == "request_timeout" {
		return http.StatusGatewayTimeout
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "ai_model_not_supported", "ai_model_disabled", "ai_model_not_enabled", "permission_denied", "forbidden":
		return http.StatusForbidden
	case "ai_channel_not_allowed":
		return http.StatusUnprocessableEntity
	case "ai_model_not_found":
		return http.StatusNotFound
	case "ai_model_param_invalid", "ai_model_config_missing", "invalid_host", "invalid_request":
		return http.StatusBadRequest
	case "invalid_api_key", "authentication_error", "unauthorized":
		return http.StatusUnauthorized
	case "rate_limit_exceeded", "too_many_requests", "rate_limited", "exceed_token_quota_limit", "quota_exceeded":
		return http.StatusTooManyRequests
	default:
		return fallback
	}
}

func errorHint(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "ai_model_not_supported", "ai_model_disabled", "ai_model_not_enabled":
		return "请在云开发控制台启用该模型，并确认当前套餐为资源点套餐；CPA 直连不属于成长计划允许来源"
	case "ai_channel_not_allowed":
		return "CloudBase 成长计划仅允许小程序 SDK 或云开发 SDK 调用；CPA 直连被平台拒绝，重试或切换模型不会解决"
	case "ai_model_config_missing":
		return "请先在云开发控制台配置 AI 模型分组并启用模型"
	case "ai_model_not_found":
		return "模型分组不存在；旧的 hunyuan-v3 分组已随 hy3 下线，请使用 cloudbase 分组"
	case "ai_model_param_invalid":
		return "请检查请求参数与模型 ID"
	case "429003":
		return "腾讯云 CloudBase 平台共享模型池 TPM 限流（非单账号额度用尽）；可切换 hy4-flash / hy4 或稍后重试"
	case "exceed_token_quota_limit", "quota_exceeded":
		return "资源点额度不足或已达到限额，请到云开发控制台检查套餐与用量"
	case "unauthorized", "invalid_api_key", "authentication_error":
		return "请检查服务端 API Key 是否正确、有效并填入插件配置"
	}
	return ""
}

func ensurePluginError(err error, cfg Config) *pluginabi.Error {
	if err == nil {
		return nil
	}
	var pluginErr *pluginabi.Error
	if errors.As(err, &pluginErr) && pluginErr != nil {
		pluginErr.Message = truncateText(redactSecrets(pluginErr.Message, cfg), maxMessageRunes)
		return pluginErr
	}
	message := truncateText(redactSecrets(err.Error(), cfg), maxMessageRunes)
	return pluginabi.NewError("plugin_error", message, http.StatusInternalServerError)
}

var (
	bearerPattern = regexp.MustCompile(`(?i)(bearer\s+)[^\s"']+`)
	secretPattern = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|secret)["']?\s*[:=]\s*["']?)[^\s,"']+`)
)

func redactSecrets(text string, cfg Config) string {
	for _, token := range []string{cfg.APIKey, cfg.AccessToken, cfg.OfficialUsageSecretID, cfg.OfficialUsageSecretKey} {
		if token != "" {
			text = strings.ReplaceAll(text, token, "[REDACTED]")
		}
	}
	for _, token := range cfg.runtimeSecrets {
		if token != "" {
			text = strings.ReplaceAll(text, token, "[REDACTED]")
		}
	}
	text = bearerPattern.ReplaceAllString(text, "${1}[REDACTED]")
	text = secretPattern.ReplaceAllString(text, "${1}[REDACTED]")
	return text
}

func scrubSecrets(text string, cfg Config) string {
	return truncateText(strings.Join(strings.Fields(redactSecrets(text, cfg)), " "), maxMessageRunes)
}

func truncateText(text string, limit int) string {
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}
