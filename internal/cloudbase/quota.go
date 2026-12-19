package cloudbase

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func (p *Plugin) fetchQuota(raw []byte) (pluginapi.QuotaFetchResponse, error) {
	var req pluginapi.QuotaFetchRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return pluginapi.QuotaFetchResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase quota request", http.StatusBadRequest)
		}
	}
	if req.Provider != "" && !strings.EqualFold(req.Provider, ProviderID) {
		return pluginapi.QuotaFetchResponse{}, nil
	}
	cred, err := parseOAuthCredential(req.StorageJSON)
	if err != nil {
		return pluginapi.QuotaFetchResponse{}, pluginabi.NewError("unauthorized", "CloudBase 登录凭据缺失或已过期，请重新授权", http.StatusUnauthorized)
	}
	cfg := p.Config()
	if cred.EnvID != "" {
		cfg.EnvID = cred.EnvID
	} else {
		cfg.EnvID = strings.TrimSpace(cfg.EnvID)
	}
	cfg.OfficialUsageEnabled = true
	cfg.OfficialUsageSecretID = cred.SecretID
	cfg.OfficialUsageSecretKey = cred.SecretKey
	cfg.OfficialUsageRegion = cred.EnvRegion
	if cfg.OfficialUsageRegion == "" {
		cfg.OfficialUsageRegion = p.Config().OfficialUsageRegion
	}
	cfg.runtimeToken = cred.Token
	cfg.runtimeSecrets = append([]string(nil), cfg.runtimeSecrets...)
	cfg.runtimeSecrets = append(cfg.runtimeSecrets, cred.SecretID, cred.SecretKey, cred.Token, cred.RefreshToken)
	ctx, cancel := context.WithTimeout(p.ctx, 45*time.Second)
	defer cancel()
	result, pluginErr := p.queryOfficialUsageWithConfig(ctx, cfg, 7)
	if pluginErr != nil {
		return pluginapi.QuotaFetchResponse{}, pluginErr
	}
	return buildCloudBaseQuotaResponse(result), nil
}

func buildCloudBaseQuotaResponse(result *OfficialUsageResult) pluginapi.QuotaFetchResponse {
	if result == nil {
		return pluginapi.QuotaFetchResponse{}
	}
	return pluginapi.QuotaFetchResponse{
		Subscription: &pluginapi.QuotaSubscription{Plan: "CloudBase AI"},
		Summary: []pluginapi.QuotaMetric{
			{Key: "tokens_7d", Label: "近 7 天 Token 用量", Value: float64(result.TotalTokens), Unit: "Token"},
			{Key: "prompt_tokens_7d", Label: "近 7 天 Prompt Token", Value: float64(result.PromptTokens), Unit: "Token"},
			{Key: "completion_tokens_7d", Label: "近 7 天 Completion Token", Value: float64(result.CompletionTokens), Unit: "Token"},
			{Key: "billing_deduct", Label: "本期资源点套餐抵扣", Value: result.DeductValue, Unit: "资源点"},
			{Key: "billing_package_deduct", Label: "本期资源包抵扣", Value: result.PackageDeductValue, Unit: "资源点"},
			{Key: "billing_report", Label: "本期按量上报", Value: result.ReportValue, Unit: "资源点"},
			{Key: "billing_history", Label: "历史周期抵扣", Value: result.HistoryDeducted, Unit: "资源点"},
		},
	}
}
