package cloudbase

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
)

const (
	tcbAPIEndpoint    = "https://tcb.tencentcloudapi.com"
	tcbAPIVersion     = "2018-06-08"
	tcbAPIService     = "tcb"
	usageQueryTimeout = 20 * time.Second
	maxUsageDays      = 30
)

type OfficialUsageResult struct {
	QueriedAt          string   `json:"queried_at"`
	WindowDays         int      `json:"window_days"`
	WindowStart        string   `json:"window_start"`
	WindowEnd          string   `json:"window_end"`
	PeriodSeconds      int64    `json:"period_seconds"`
	PromptTokens       int64    `json:"prompt_tokens"`
	CompletionTokens   int64    `json:"completion_tokens"`
	TotalTokens        int64    `json:"total_tokens"`
	SampleCount        int      `json:"sample_count"`
	BillingStart       string   `json:"billing_start"`
	BillingEnd         string   `json:"billing_end"`
	DeductValue        float64  `json:"deduct_value"`
	PackageDeductValue float64  `json:"package_deduct_value"`
	ReportValue        float64  `json:"report_value"`
	HistoryDeducted    float64  `json:"history_deducted"`
	Notes              []string `json:"notes,omitempty"`
}

type curveDataResponse struct {
	StartTime  string    `json:"StartTime"`
	EndTime    string    `json:"EndTime"`
	MetricName string    `json:"MetricName"`
	Period     int64     `json:"Period"`
	Values     []int64   `json:"Values"`
	Time       []int64   `json:"Time"`
	NewValues  []float64 `json:"NewValues"`
	Statistics string    `json:"Statistics"`
	RequestID  string    `json:"RequestId"`
}

type creditsUsageResponse struct {
	DeductValue        float64 `json:"DeductValue"`
	PackageDeductValue float64 `json:"PackageDeductValue"`
	ReportValue        float64 `json:"ReportValue"`
	HistoryDeducted    float64 `json:"HistoryDeducted"`
	RequestID          string  `json:"RequestId"`
}

type envAccountCircleResponse struct {
	StartTime string `json:"StartTime"`
	EndTime   string `json:"EndTime"`
	RequestID string `json:"RequestId"`
}

type tencentError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

type tencentEnvelope struct {
	Response json.RawMessage `json:"Response"`
}

type tencentErrorEnvelope struct {
	Error     *tencentError `json:"Error"`
	RequestID string        `json:"RequestId"`
}

func (p *Plugin) queryOfficialUsage(days int) (*OfficialUsageResult, *pluginabi.Error) {
	cfg := p.Config()
	if !cfg.OfficialUsageEnabled {
		return nil, pluginabi.NewError("official_usage_disabled", "官方用量查询未启用：请在插件配置开启 official_usage_enabled 并填写只读 SecretId/SecretKey", http.StatusBadRequest)
	}
	return p.queryOfficialUsageWithConfig(p.ctx, cfg, days)
}

func (p *Plugin) queryOfficialUsageWithConfig(ctx context.Context, cfg Config, days int) (*OfficialUsageResult, *pluginabi.Error) {
	if cfg.OfficialUsageSecretID == "" || cfg.OfficialUsageSecretKey == "" {
		return nil, pluginabi.NewError("official_usage_not_configured", "缺少 official_usage_secret_id 或 official_usage_secret_key", http.StatusBadRequest)
	}
	if err := validateEnvID(cfg.EnvID); err != nil {
		return nil, pluginabi.NewError("official_usage_not_configured", "官方用量查询需要有效的 env_id: "+err.Error(), http.StatusBadRequest)
	}
	if err := validateUsageRegion(cfg.OfficialUsageRegion); err != nil {
		return nil, pluginabi.NewError("official_usage_not_configured", err.Error(), http.StatusBadRequest)
	}
	if days <= 0 {
		days = 7
	}
	if days > maxUsageDays {
		return nil, pluginabi.NewError("invalid_request", "days must be between 1 and 30", http.StatusBadRequest)
	}

	now := shanghaiTime(p.now())
	windowStart := now.AddDate(0, 0, -(days - 1)).Format("2006-01-02 00:00:00")
	windowEnd := now.Format("2006-01-02 15:04:05")

	circleRaw, pluginErr := p.callTencentTCB(ctx, cfg, "DescribeEnvAccountCircle", map[string]any{
		"EnvId": cfg.EnvID,
	})
	if pluginErr != nil {
		return nil, pluginErr
	}
	var circle envAccountCircleResponse
	if err := json.Unmarshal(circleRaw, &circle); err != nil {
		return nil, pluginabi.NewError("official_usage_invalid_response", "腾讯云返回的计费周期数据无法解析", http.StatusBadGateway)
	}
	billingStart, billingEnd := billingDateRange(circle.StartTime, circle.EndTime, now)

	creditsRaw, pluginErr := p.callTencentTCB(ctx, cfg, "DescribeCreditsUsage", map[string]any{
		"EnvId":     cfg.EnvID,
		"StartDate": billingStart,
		"EndDate":   billingEnd,
	})
	if pluginErr != nil {
		return nil, pluginErr
	}
	var credits creditsUsageResponse
	if err := json.Unmarshal(creditsRaw, &credits); err != nil {
		return nil, pluginabi.NewError("official_usage_invalid_response", "腾讯云返回的资源点用量数据无法解析", http.StatusBadGateway)
	}

	metrics := []string{"AITotalTokenNumPkg", "AIPromptTokenNumPkg", "AICompletionTokenNumPkg"}
	var (
		values      = make(map[string]int64, len(metrics))
		sampleCount int
		period      int64
	)
	for _, metric := range metrics {
		payload := map[string]any{
			"EnvId":      cfg.EnvID,
			"MetricName": metric,
			"StartTime":  windowStart,
			"EndTime":    windowEnd,
		}
		if cfg.OfficialUsageWxAppID != "" {
			payload["WxAppId"] = cfg.OfficialUsageWxAppID
		}
		raw, pluginErr := p.callTencentTCB(ctx, cfg, "DescribeCurveData", payload)
		if pluginErr != nil {
			return nil, pluginErr
		}
		var curve curveDataResponse
		if err := json.Unmarshal(raw, &curve); err != nil {
			return nil, pluginabi.NewError("official_usage_invalid_response", "腾讯云返回的监控曲线数据无法解析", http.StatusBadGateway)
		}
		sum, count := sumCurveValues(curve.Values, curve.NewValues)
		values[metric] = sum
		if count > sampleCount {
			sampleCount = count
		}
		if curve.Period > period {
			period = curve.Period
		}
	}

	promptTokens := values["AIPromptTokenNumPkg"]
	completionTokens := values["AICompletionTokenNumPkg"]
	totalTokens := values["AITotalTokenNumPkg"]
	if totalTokens == 0 && promptTokens+completionTokens > 0 {
		totalTokens = promptTokens + completionTokens
	}
	result := &OfficialUsageResult{
		QueriedAt:          now.Format(time.RFC3339),
		WindowDays:         days,
		WindowStart:        windowStart,
		WindowEnd:          windowEnd,
		PeriodSeconds:      period,
		PromptTokens:       promptTokens,
		CompletionTokens:   completionTokens,
		TotalTokens:        totalTokens,
		SampleCount:        sampleCount,
		BillingStart:       billingStart,
		BillingEnd:         billingEnd,
		DeductValue:        credits.DeductValue,
		PackageDeductValue: credits.PackageDeductValue,
		ReportValue:        credits.ReportValue,
		HistoryDeducted:    credits.HistoryDeducted,
		Notes: []string{
			"Token 来自腾讯云监控曲线采样值合计（估算），非资源包剩余额度。",
			"资源点用量按当前计费周期汇总，存在 T+1 对账延迟。",
		},
	}
	p.setOfficialUsageResult(result)
	return result, nil
}

func billingDateRange(startRaw, endRaw string, now time.Time) (string, string) {
	start := validDatePrefix(startRaw)
	end := validDatePrefix(endRaw)
	if start == "" || end == "" {
		start = now.Format("2006-01") + "-01"
		end = now.Format("2006-01-02")
	}
	return start, end
}

func validDatePrefix(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < 10 {
		return ""
	}
	prefix := value[:10]
	if _, err := time.Parse("2006-01-02", prefix); err != nil {
		return ""
	}
	return prefix
}

func sumCurveValues(values []int64, newValues []float64) (int64, int) {
	if len(newValues) > 0 {
		var total float64
		count := 0
		for _, value := range newValues {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				continue
			}
			total += value
			count++
		}
		if count > 0 {
			return int64(math.Round(total)), count
		}
	}
	var total int64
	for _, value := range values {
		total += value
	}
	return total, len(values)
}

func (p *Plugin) callTencentTCB(ctx context.Context, cfg Config, action string, payload any) (json.RawMessage, *pluginabi.Error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, pluginabi.NewError("official_usage_request", "无法构建腾讯云请求", http.StatusBadRequest)
	}
	endpoint := strings.TrimSpace(p.usageEndpoint)
	if endpoint == "" {
		endpoint = tcbAPIEndpoint
	}
	queryCtx, cancel := context.WithTimeout(ctx, usageQueryTimeout)
	defer cancel()
	req, err := newTC3Request(queryCtx, endpoint, cfg.OfficialUsageSecretID, cfg.OfficialUsageSecretKey, cfg.OfficialUsageRegion, action, body, p.now())
	if err != nil {
		return nil, pluginabi.NewError("official_usage_request", "无法签署腾讯云请求", http.StatusInternalServerError)
	}
	if cfg.runtimeToken != "" {
		req.Header.Set("X-TC-Token", cfg.runtimeToken)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		status := http.StatusBadGateway
		code := "official_usage_transport"
		message := "无法连接腾讯云 API"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(queryCtx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
			code = "official_usage_timeout"
			message = "腾讯云 API 请求超时"
		}
		if detail := scrubUsageSecrets(err.Error(), cfg); detail != "" {
			message += ": " + detail
		}
		return nil, pluginabi.NewError(code, message, status)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, pluginabi.NewError("official_usage_response", "读取腾讯云 API 响应失败", http.StatusBadGateway)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if pluginErr := tencentAPIError(action, resp.StatusCode, raw, cfg); pluginErr != nil {
			return nil, pluginErr
		}
		return nil, pluginabi.NewError("official_usage_http", fmt.Sprintf("腾讯云 API 返回 HTTP %d", resp.StatusCode), http.StatusBadGateway)
	}
	var envelope tencentEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope.Response) == 0 {
		return nil, pluginabi.NewError("official_usage_invalid_response", "腾讯云 API 返回了无法解析的响应", http.StatusBadGateway)
	}
	if pluginErr := tencentResponseError(action, envelope.Response, resp.StatusCode, cfg); pluginErr != nil {
		return nil, pluginErr
	}
	return envelope.Response, nil
}

func tencentResponseError(action string, response json.RawMessage, status int, cfg Config) *pluginabi.Error {
	var errEnvelope tencentErrorEnvelope
	if json.Unmarshal(response, &errEnvelope) != nil || errEnvelope.Error == nil || strings.TrimSpace(errEnvelope.Error.Code) == "" {
		return nil
	}
	code := strings.TrimSpace(errEnvelope.Error.Code)
	message := strings.TrimSpace(errEnvelope.Error.Message)
	if message == "" {
		message = "Tencent Cloud API error"
	}
	httpStatus := statusForTencentError(code, status)
	text := fmt.Sprintf("Tencent Cloud %s failed (%s): %s", action, code, message)
	if errEnvelope.RequestID != "" {
		text += " [request_id=" + errEnvelope.RequestID + "]"
	}
	text = truncateText(redactUsageSecrets(text, cfg), maxMessageRunes)
	return pluginabi.NewError(code, text, httpStatus)
}

func tencentAPIError(action string, status int, body []byte, cfg Config) *pluginabi.Error {
	var envelope tencentEnvelope
	if json.Unmarshal(body, &envelope) == nil && len(envelope.Response) > 0 {
		if pluginErr := tencentResponseError(action, envelope.Response, status, cfg); pluginErr != nil {
			return pluginErr
		}
	}
	text := fmt.Sprintf("Tencent Cloud %s failed (HTTP %d)", action, status)
	if detail := scrubUsageSecrets(string(body), cfg); detail != "" {
		text += ": " + detail
	}
	httpStatus := status
	if httpStatus < 400 || httpStatus > 599 {
		httpStatus = http.StatusBadGateway
	}
	return pluginabi.NewError("official_usage_http", truncateText(redactUsageSecrets(text, cfg), maxMessageRunes), httpStatus)
}

func statusForTencentError(code string, fallback int) int {
	lower := strings.ToLower(strings.TrimSpace(code))
	switch {
	case strings.HasPrefix(lower, "authfailure"), strings.HasPrefix(lower, "unauthorizedoperation"), strings.HasPrefix(lower, "invalidtoken"):
		return http.StatusForbidden
	case strings.HasPrefix(lower, "resourcenotfound"), strings.HasPrefix(lower, "resourceunavailable"):
		return http.StatusNotFound
	case strings.HasPrefix(lower, "requestlimitexceeded"), strings.HasPrefix(lower, "limitexceeded"):
		return http.StatusTooManyRequests
	case strings.HasPrefix(lower, "invalidparameter"), strings.HasPrefix(lower, "missingparameter"):
		return http.StatusBadRequest
	default:
		if fallback >= 400 && fallback <= 599 {
			return fallback
		}
		return http.StatusBadGateway
	}
}

func redactUsageSecrets(text string, cfg Config) string {
	for _, secret := range []string{cfg.OfficialUsageSecretKey, cfg.OfficialUsageSecretID, cfg.runtimeToken} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return redactSecrets(text, cfg)
}

func scrubUsageSecrets(text string, cfg Config) string {
	return truncateText(strings.Join(strings.Fields(redactUsageSecrets(text, cfg)), " "), maxMessageRunes)
}

func (p *Plugin) setOfficialUsageResult(result *OfficialUsageResult) {
	if result == nil {
		return
	}
	copy := *result
	copy.Notes = append([]string(nil), result.Notes...)
	p.officialUsageMu.Lock()
	p.officialUsage = &copy
	p.officialUsageMu.Unlock()
}

func (p *Plugin) officialUsageSnapshot() *OfficialUsageResult {
	p.officialUsageMu.RLock()
	defer p.officialUsageMu.RUnlock()
	if p.officialUsage == nil {
		return nil
	}
	copy := *p.officialUsage
	copy.Notes = append([]string(nil), p.officialUsage.Notes...)
	return &copy
}

func (p *Plugin) clearOfficialUsage() {
	p.officialUsageMu.Lock()
	p.officialUsage = nil
	p.officialUsageMu.Unlock()
}

func newTC3Request(ctx context.Context, endpoint, secretID, secretKey, region, action string, payload []byte, now time.Time) (*http.Request, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("invalid Tencent Cloud endpoint")
	}
	host := strings.ToLower(parsed.Host)
	contentType := "application/json; charset=utf-8"
	timestamp := now.Unix()
	utcDate := now.UTC().Format("2006-01-02")
	payloadHash := sha256Hex(payload)
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\n"
	signedHeaders := "content-type;host"
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	scope := utcDate + "/" + tcbAPIService + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + strconv.FormatInt(timestamp, 10) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+secretKey), []byte(utcDate))
	secretService := hmacSHA256(secretDate, []byte(tcbAPIService))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(secretSigning, []byte(stringToSign)))
	authorization := "TC3-HMAC-SHA256 Credential=" + secretID + "/" + scope + ", SignedHeaders=" + signedHeaders + ", Signature=" + signature
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Host = host
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Version", tcbAPIVersion)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))
	req.Header.Set("X-TC-Region", region)
	req.Header.Set("Authorization", authorization)
	return req, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}
