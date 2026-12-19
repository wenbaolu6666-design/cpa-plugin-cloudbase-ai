package cloudbase

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

type resourcePackMetric struct {
	ResourceType string  `json:"ResourceType"`
	MetricName   string  `json:"MetricName"`
	TotalValue   float64 `json:"TotalValue"`
	LeftValue    float64 `json:"LeftValue"`
}

type envPostpayPackageResponse struct {
	MetricUsedList []resourcePackMetric `json:"MetricUsedList"`
}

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
	metrics, pluginErr := p.queryResourcePackBalance(ctx, cfg)
	if pluginErr != nil {
		return pluginapi.QuotaFetchResponse{}, pluginErr
	}
	response := buildCloudBaseQuotaResponse(metrics)
	if result, usageErr := p.queryOfficialUsageWithConfig(ctx, cfg, 7); usageErr == nil {
		appendCloudBaseUsageQuota(&response, result)
	}
	return response, nil
}

func (p *Plugin) queryResourcePackBalance(ctx context.Context, cfg Config) ([]resourcePackMetric, *pluginabi.Error) {
	if err := validateEnvID(cfg.EnvID); err != nil {
		return nil, pluginabi.NewError("quota_not_configured", "额度查询需要有效的 env_id: "+err.Error(), http.StatusBadRequest)
	}
	raw, pluginErr := p.callTencentTCB(ctx, cfg, "DescribeEnvPostpayPackage", map[string]any{"EnvId": cfg.EnvID})
	if pluginErr != nil {
		return nil, pluginErr
	}
	var response envPostpayPackageResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, pluginabi.NewError("quota_invalid_response", "腾讯云返回的资源包余额数据无法解析", http.StatusBadGateway)
	}
	return response.MetricUsedList, nil
}

func buildCloudBaseQuotaResponse(metrics []resourcePackMetric) pluginapi.QuotaFetchResponse {
	response := pluginapi.QuotaFetchResponse{
		Subscription: &pluginapi.QuotaSubscription{Plan: "CloudBase AI"},
	}
	var buckets []pluginapi.QuotaBucket
	for _, metric := range metrics {
		switch metric.ResourceType {
		case "TOKEN":
			response.Summary = append(response.Summary,
				pluginapi.QuotaMetric{Key: "token_remaining", Label: "Token 剩余额度", Value: metric.LeftValue, Unit: "Token"},
				pluginapi.QuotaMetric{Key: "token_total", Label: "Token 总额度", Value: metric.TotalValue, Unit: "Token"},
				pluginapi.QuotaMetric{Key: "token_used", Label: "Token 已用额度", Value: metric.TotalValue - metric.LeftValue, Unit: "Token"},
			)
			buckets = append(buckets, pluginapi.QuotaBucket{
				Window: "Token", RemainingFraction: remainingFraction(metric.TotalValue, metric.LeftValue),
				Description: "剩余 " + formatQuotaValue(metric.LeftValue) + " / " + formatQuotaValue(metric.TotalValue) + " Token",
			})
		case "AI_IMAGE":
			response.Summary = append(response.Summary,
				pluginapi.QuotaMetric{Key: "image_remaining", Label: "生图剩余额度", Value: metric.LeftValue, Unit: "张"},
				pluginapi.QuotaMetric{Key: "image_total", Label: "生图总额度", Value: metric.TotalValue, Unit: "张"},
				pluginapi.QuotaMetric{Key: "image_used", Label: "生图已用额度", Value: metric.TotalValue - metric.LeftValue, Unit: "张"},
			)
			buckets = append(buckets, pluginapi.QuotaBucket{
				Window: "生图", RemainingFraction: remainingFraction(metric.TotalValue, metric.LeftValue),
				Description: "剩余 " + formatQuotaValue(metric.LeftValue) + " / " + formatQuotaValue(metric.TotalValue) + " 张",
			})
		}
	}
	if len(buckets) > 0 {
		response.Groups = []pluginapi.QuotaGroup{{DisplayName: "成长计划资源包", Buckets: buckets}}
	}
	return response
}

func appendCloudBaseUsageQuota(response *pluginapi.QuotaFetchResponse, result *OfficialUsageResult) {
	if response == nil || result == nil {
		return
	}
	response.Summary = append(response.Summary,
		pluginapi.QuotaMetric{Key: "tokens_7d", Label: "近 7 天 Token 用量", Value: float64(result.TotalTokens), Unit: "Token"},
		pluginapi.QuotaMetric{Key: "prompt_tokens_7d", Label: "近 7 天 Prompt Token", Value: float64(result.PromptTokens), Unit: "Token"},
		pluginapi.QuotaMetric{Key: "completion_tokens_7d", Label: "近 7 天 Completion Token", Value: float64(result.CompletionTokens), Unit: "Token"},
		pluginapi.QuotaMetric{Key: "billing_deduct", Label: "本期资源点套餐抵扣", Value: result.DeductValue, Unit: "资源点"},
		pluginapi.QuotaMetric{Key: "billing_package_deduct", Label: "本期资源包抵扣", Value: result.PackageDeductValue, Unit: "资源点"},
		pluginapi.QuotaMetric{Key: "billing_report", Label: "本期按量上报", Value: result.ReportValue, Unit: "资源点"},
		pluginapi.QuotaMetric{Key: "billing_history", Label: "历史周期抵扣", Value: result.HistoryDeducted, Unit: "资源点"},
	)
}

func remainingFraction(total, left float64) float64 {
	if total <= 0 {
		return 0
	}
	fraction := left / total
	if fraction < 0 {
		return 0
	}
	if fraction > 1 {
		return 1
	}
	return fraction
}

func formatQuotaValue(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
