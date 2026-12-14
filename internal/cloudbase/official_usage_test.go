package cloudbase

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func TestTC3SigningVector(t *testing.T) {
	payload := []byte(`{"EnvId":"prod-abc","StartDate":"2026-12-01","EndDate":"2026-12-31"}`)
	now := time.Unix(1765771200, 0).UTC()
	req, err := newTC3Request(context.Background(), "https://tcb.tencentcloudapi.com", "AKIDtest123", "secretKeyTest456", "ap-shanghai", "DescribeCreditsUsage", payload, now)
	if err != nil {
		t.Fatalf("newTC3Request: %v", err)
	}
	const wantAuth = "TC3-HMAC-SHA256 Credential=AKIDtest123/2025-12-15/tcb/tc3_request, SignedHeaders=content-type;host, Signature=f1a3a8ccfdc5ecab6b981e53d966cde0cbcfffa2c946f3ee7092f4c93f91f0f8"
	if got := req.Header.Get("Authorization"); got != wantAuth {
		t.Fatalf("Authorization = %q, want %q", got, wantAuth)
	}
	if req.Header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", req.Header.Get("Content-Type"))
	}
	if req.Header.Get("X-TC-Action") != "DescribeCreditsUsage" || req.Header.Get("X-TC-Version") != tcbAPIVersion ||
		req.Header.Get("X-TC-Region") != "ap-shanghai" || req.Header.Get("X-TC-Timestamp") != "1765771200" {
		t.Fatalf("unexpected TC headers: %#v", req.Header)
	}
	body, _ := io.ReadAll(req.Body)
	if !bytes.Equal(body, payload) {
		t.Fatalf("payload changed: %s", body)
	}
}

func TestOfficialUsageQueryThroughMockAPI(t *testing.T) {
	var (
		mu      sync.Mutex
		actions []string
		bodies  = make(map[string]map[string]any)
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		action := r.Header.Get("X-TC-Action")
		mu.Lock()
		actions = append(actions, action)
		bodies[action+"|"+scalarString(payload["MetricName"])] = payload
		mu.Unlock()
		if r.Method != http.MethodPost || r.Header.Get("X-TC-Version") != tcbAPIVersion || r.Header.Get("X-TC-Region") != "ap-shanghai" {
			t.Errorf("unexpected TC request method=%s version=%q region=%q", r.Method, r.Header.Get("X-TC-Version"), r.Header.Get("X-TC-Region"))
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=AKIDusage-test/2026-12-15/tcb/tc3_request, SignedHeaders=content-type;host, Signature=") {
			t.Errorf("unexpected Authorization header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "DescribeEnvAccountCircle":
			_, _ = io.WriteString(w, `{"Response":{"StartTime":"2026-12-01 00:00:00","EndTime":"2026-12-31 23:59:59","RequestId":"circle-1"}}`)
		case "DescribeCreditsUsage":
			_, _ = io.WriteString(w, `{"Response":{"DeductValue":12.5,"PackageDeductValue":3.25,"ReportValue":0.5,"HistoryDeducted":1.25,"RequestId":"credits-1"}}`)
		case "DescribeCurveData":
			switch scalarString(payload["MetricName"]) {
			case "AITotalTokenNumPkg":
				_, _ = io.WriteString(w, `{"Response":{"MetricName":"AITotalTokenNumPkg","Period":3600,"Time":[1,2],"Values":[100,200],"NewValues":[200.5,299.5],"RequestId":"total-1"}}`)
			case "AIPromptTokenNumPkg":
				_, _ = io.WriteString(w, `{"Response":{"MetricName":"AIPromptTokenNumPkg","Period":3600,"Time":[1,2],"Values":[60,120],"RequestId":"prompt-1"}}`)
			case "AICompletionTokenNumPkg":
				_, _ = io.WriteString(w, `{"Response":{"MetricName":"AICompletionTokenNumPkg","Period":3600,"Time":[1,2],"NewValues":[50.5,69.5],"RequestId":"completion-1"}}`)
			default:
				t.Errorf("unexpected metric %q", payload["MetricName"])
			}
		default:
			t.Errorf("unexpected action %q", action)
		}
	}))
	defer server.Close()

	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc"
	cfg.APIKey = "cloudbase-api-key"
	cfg.OfficialUsageEnabled = true
	cfg.OfficialUsageSecretID = "AKIDusage-test"
	cfg.OfficialUsageSecretKey = "usage-secret-key"
	cfg.OfficialUsageRegion = "ap-shanghai"
	cfg.OfficialUsageWxAppID = "wxapp-123"
	p := configuredPlugin(t, cfg, nil)
	p.usageEndpoint = server.URL
	p.nowFn = func() time.Time {
		return time.Date(2026, 12, 15, 12, 0, 0, 0, shanghaiLocation)
	}

	response, err := p.handleOfficialUsageQuery([]byte(`{"days":7}`))
	if err != nil {
		t.Fatalf("handle official usage: %v", err)
	}
	mgmt, ok := response.(pluginapi.ManagementResponse)
	if !ok || mgmt.StatusCode != http.StatusOK {
		t.Fatalf("management response = %#v", response)
	}
	if strings.Contains(string(mgmt.Body), "usage-secret-key") || strings.Contains(string(mgmt.Body), "AKIDusage-test") {
		t.Fatalf("management response leaked official usage credentials: %s", mgmt.Body)
	}
	var envelope struct {
		Result OfficialUsageResult `json:"result"`
	}
	if err := json.Unmarshal(mgmt.Body, &envelope); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	result := envelope.Result
	if result.TotalTokens != 500 || result.PromptTokens != 180 || result.CompletionTokens != 120 || result.SampleCount != 2 {
		t.Fatalf("token result = %#v", result)
	}
	if result.PeriodSeconds != 3600 || result.WindowDays != 7 || result.WindowStart != "2026-12-09 00:00:00" || result.WindowEnd != "2026-12-15 12:00:00" {
		t.Fatalf("window result = %#v", result)
	}
	if result.DeductValue != 12.5 || result.PackageDeductValue != 3.25 || result.ReportValue != 0.5 || result.HistoryDeducted != 1.25 || result.BillingStart != "2026-12-01" || result.BillingEnd != "2026-12-31" {
		t.Fatalf("credits result = %#v", result)
	}
	if len(result.Notes) != 2 || !strings.Contains(result.Notes[0], "采样值合计") {
		t.Fatalf("notes = %#v", result.Notes)
	}

	mu.Lock()
	if len(actions) != 5 {
		t.Fatalf("actions = %#v, want 5", actions)
	}
	for action, payload := range bodies {
		if strings.HasPrefix(action, "DescribeCurveData|") && payload["WxAppId"] != "wxapp-123" {
			t.Fatalf("WxAppId missing for %s: %#v", action, payload)
		}
	}
	credits := bodies["DescribeCreditsUsage|"]
	if credits["EnvId"] != "prod-abc" || credits["StartDate"] != "2026-12-01" || credits["EndDate"] != "2026-12-31" {
		t.Fatalf("credits request = %#v", credits)
	}
	mu.Unlock()

	state := p.buildPanelState()
	if state.OfficialUsage.Result == nil || state.OfficialUsage.Result.TotalTokens != 500 || !state.OfficialUsage.CanQuery {
		t.Fatalf("cached official usage = %#v", state.OfficialUsage)
	}
}

func TestOfficialUsageErrorRedactionAndNoRetry(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"AuthFailure.SecretIdNotFound","Message":"bad AKIDusage-test usage-secret-key"},"RequestId":"req-err-1"}}`)
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc"
	cfg.OfficialUsageEnabled = true
	cfg.OfficialUsageSecretID = "AKIDusage-test"
	cfg.OfficialUsageSecretKey = "usage-secret-key"
	cfg.OfficialUsageRegion = "ap-shanghai"
	p := configuredPlugin(t, cfg, nil)
	p.usageEndpoint = server.URL
	_, pluginErr := p.queryOfficialUsage(7)
	if pluginErr == nil || pluginErr.HTTPStatus != http.StatusForbidden || pluginErr.Code != "AuthFailure.SecretIdNotFound" {
		t.Fatalf("error = %#v", pluginErr)
	}
	if strings.Contains(pluginErr.Message, "AKIDusage-test") || strings.Contains(pluginErr.Message, "usage-secret-key") {
		t.Fatalf("secret leaked in error: %q", pluginErr.Message)
	}
	if !strings.Contains(pluginErr.Message, "[REDACTED]") || !strings.Contains(pluginErr.Message, "req-err-1") {
		t.Fatalf("redaction/request id missing: %q", pluginErr.Message)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no retry)", calls)
	}
	if got := p.officialUsageSnapshot(); got != nil {
		t.Fatalf("failed query should not cache result: %#v", got)
	}
}

func TestOfficialUsageDisabledAndValidation(t *testing.T) {
	p := NewPlugin(nil)
	if _, err := p.queryOfficialUsage(7); err == nil || err.Code != "official_usage_disabled" || err.HTTPStatus != http.StatusBadRequest {
		t.Fatalf("disabled error = %#v", err)
	}
	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc"
	cfg.OfficialUsageEnabled = true
	p = configuredPlugin(t, cfg, nil)
	if _, err := p.queryOfficialUsage(7); err == nil || err.Code != "official_usage_not_configured" {
		t.Fatalf("missing credential error = %#v", err)
	}
	cfg.OfficialUsageSecretID = "AKID"
	cfg.OfficialUsageSecretKey = "SECRET"
	cfg.OfficialUsageRegion = "bad region"
	p = configuredPlugin(t, cfg, nil)
	if _, err := p.queryOfficialUsage(7); err == nil || err.Code != "official_usage_not_configured" {
		t.Fatalf("bad region error = %#v", err)
	}
}

func TestSumCurveValues(t *testing.T) {
	total, count := sumCurveValues([]int64{10, 20}, []float64{5.5, 6.5, 7})
	if total != 19 || count != 3 {
		t.Fatalf("sumCurveValues = %d/%d, want 19/3", total, count)
	}
	total, count = sumCurveValues([]int64{10, 20}, nil)
	if total != 30 || count != 2 {
		t.Fatalf("fallback sumCurveValues = %d/%d", total, count)
	}
}

func TestBillingDateRangeFallback(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, shanghaiLocation)
	start, end := billingDateRange("bad", "2026-12-31", now)
	if start != "2026-12-01" || end != "2026-12-15" {
		t.Fatalf("fallback billing dates = %q/%q", start, end)
	}
	start, end = billingDateRange("2026-11-20 00:00:00", "2026-12-19 23:59:59", now)
	if start != "2026-11-20" || end != "2026-12-19" {
		t.Fatalf("parsed billing dates = %q/%q", start, end)
	}
}

func TestOfficialUsageManagementRouteMethodGuard(t *testing.T) {
	p := NewPlugin(nil)
	response := managementCall(t, p, http.MethodGet, "/v0/management/cloudbase-ai/api/official-usage")
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET official usage status = %d, want 405", response.StatusCode)
	}
	raw, _ := json.Marshal(pluginapi.ManagementRequest{Method: http.MethodPost, Path: "/v0/management/cloudbase-ai/api/official-usage", Body: []byte(`{"days":7}`)})
	result, err := p.HandleMethod(pluginabi.MethodManagementHandle, raw)
	if err != nil {
		t.Fatalf("POST official usage: %v", err)
	}
	mgmt := result.(pluginapi.ManagementResponse)
	if mgmt.StatusCode != http.StatusBadRequest || !strings.Contains(string(mgmt.Body), "official_usage_disabled") {
		t.Fatalf("disabled management response = %d %s", mgmt.StatusCode, mgmt.Body)
	}
}
