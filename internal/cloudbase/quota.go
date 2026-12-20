package cloudbase

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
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

type postpayPackageDetail struct {
	MetricName string  `json:"MetricName"`
	LeftValue  float64 `json:"LeftValue"`
	TotalValue float64 `json:"TotalValue"`
}

type postpayPackageInfo struct {
	CreateTime   string `json:"CreateTime"`
	ExpireTime   string `json:"ExpireTime"`
	Status       int    `json:"Status"`
	Detail       string `json:"Detail"`
	ResourceID   string `json:"ResourceId"`
	ResourceType string `json:"ResourceType"`
}

type envPostpayPackageResponse struct {
	MetricUsedList        []resourcePackMetric `json:"MetricUsedList"`
	EnvPostpayPackageInfo []postpayPackageInfo `json:"EnvPostpayPackageInfoList"`
}

type resourcePackBalance struct {
	Metrics []resourcePackMetric
	Expires map[string]packExpiry
}

type packExpiry struct {
	ExpireTime string
	Active     bool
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
	balance, pluginErr := p.queryResourcePackBalance(ctx, cfg)
	if pluginErr != nil {
		return pluginapi.QuotaFetchResponse{}, pluginErr
	}
	response := buildCloudBaseQuotaResponse(balance, cfg.OfficialUsageRegion)
	if result, usageErr := p.queryOfficialUsageWithConfig(ctx, cfg, 7); usageErr == nil {
		appendCloudBaseUsageQuota(&response, result)
	}
	return response, nil
}

func (p *Plugin) queryResourcePackBalance(ctx context.Context, cfg Config) (resourcePackBalance, *pluginabi.Error) {
	if err := validateEnvID(cfg.EnvID); err != nil {
		return resourcePackBalance{}, pluginabi.NewError("quota_not_configured", "额度查询需要有效的 env_id: "+err.Error(), http.StatusBadRequest)
	}
	raw, pluginErr := p.callTencentTCB(ctx, cfg, "DescribeEnvPostpayPackage", map[string]any{"EnvId": cfg.EnvID})
	if pluginErr != nil {
		return resourcePackBalance{}, pluginErr
	}
	var response envPostpayPackageResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return resourcePackBalance{}, pluginabi.NewError("quota_invalid_response", "腾讯云返回的资源包余额数据无法解析", http.StatusBadGateway)
	}
	metrics := append([]resourcePackMetric(nil), response.MetricUsedList...)
	expiries := map[string]packExpiry{}
	byType := map[string]resourcePackMetric{}
	for _, pack := range response.EnvPostpayPackageInfo {
		resourceType := strings.ToUpper(strings.TrimSpace(pack.ResourceType))
		var details []postpayPackageDetail
		if json.Unmarshal([]byte(pack.Detail), &details) != nil {
			continue
		}
		if resourceType == "" && len(details) > 0 {
			resourceType = resourceTypeForMetricName(details[0].MetricName)
		}
		for _, detail := range details {
			metric := byType[resourceType]
			metric.ResourceType = resourceType
			metric.TotalValue += detail.TotalValue
			metric.LeftValue += detail.LeftValue
			byType[resourceType] = metric
			if expiry, exists := expiries[resourceType]; !exists || (expiry.Active && !pack.Active()) {
				expiries[resourceType] = packExpiry{ExpireTime: strings.TrimSpace(pack.ExpireTime), Active: pack.Active()}
			}
		}
	}
	if len(metrics) == 0 {
		for _, metric := range byType {
			metrics = append(metrics, metric)
		}
		sort.Slice(metrics, func(i, j int) bool {
			return metricOrder(metrics[i].ResourceType) < metricOrder(metrics[j].ResourceType)
		})
	}
	return resourcePackBalance{Metrics: metrics, Expires: expiries}, nil
}

func (p postpayPackageInfo) Active() bool { return p.Status == 0 }

func resourceTypeForMetricName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "token", "hy4", "deepseek", "hunyuan", "glm", "kimi", "qwen", "minimax":
		return "TOKEN"
	case "imagenum", "image":
		return "AI_IMAGE"
	default:
		if strings.Contains(strings.ToLower(name), "token") {
			return "TOKEN"
		}
		if strings.Contains(strings.ToLower(name), "image") {
			return "AI_IMAGE"
		}
		return strings.ToUpper(strings.TrimSpace(name))
	}
}

func metricOrder(resourceType string) int {
	switch resourceType {
	case "TOKEN":
		return 0
	case "AI_IMAGE":
		return 1
	default:
		return 2
	}
}

func buildCloudBaseQuotaResponse(balance resourcePackBalance, region string) pluginapi.QuotaFetchResponse {
	response := pluginapi.QuotaFetchResponse{
		Subscription: &pluginapi.QuotaSubscription{Plan: "CloudBase AI"},
	}
	var buckets []pluginapi.QuotaBucket
	for _, metric := range balance.Metrics {
		switch metric.ResourceType {
		case "TOKEN":
			description := "剩余 " + formatCompactNumber(metric.LeftValue) + " / " + formatCompactNumber(metric.TotalValue) + " Token"
			if expiry, ok := balance.Expires["TOKEN"]; ok && expiry.ExpireTime != "" {
				description += formatExpiryHint(expiry.ExpireTime, region)
			}
			buckets = append(buckets, pluginapi.QuotaBucket{
				Window: "Token", RemainingFraction: remainingFraction(metric.TotalValue, metric.LeftValue),
				ResetTime:   normalizeResetTime(balance.Expires["TOKEN"].ExpireTime, region),
				Description: description,
			})
		case "AI_IMAGE":
			description := "剩余 " + formatCompactNumber(metric.LeftValue) + " / " + formatCompactNumber(metric.TotalValue) + " 张"
			if expiry, ok := balance.Expires["AI_IMAGE"]; ok && expiry.ExpireTime != "" {
				description += formatExpiryHint(expiry.ExpireTime, region)
			}
			buckets = append(buckets, pluginapi.QuotaBucket{
				Window: "生图", RemainingFraction: remainingFraction(metric.TotalValue, metric.LeftValue),
				ResetTime:   normalizeResetTime(balance.Expires["AI_IMAGE"].ExpireTime, region),
				Description: description,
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
	return formatCompactNumber(value)
}

func formatCompactNumber(value float64) string {
	format := func(number float64, divisor float64, unit string) string {
		scaled := number / divisor
		if scaled == float64(int64(scaled)) {
			return strconv.FormatInt(int64(scaled), 10) + unit
		}
		return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(scaled, 'f', 2, 64), "0"), ".") + unit
	}
	absolute := value
	sign := ""
	if absolute < 0 {
		sign = "-"
		absolute = -absolute
	}
	switch {
	case absolute >= 100000000:
		return sign + format(absolute, 100000000, " 亿")
	case absolute >= 10000:
		return sign + format(absolute, 10000, " 万")
	default:
		return strings.TrimSpace(strconv.FormatFloat(value, 'f', -1, 64))
	}
}

func normalizeResetTime(raw, region string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	location := shanghaiLocation
	if parsed, err := time.LoadLocation(region); err == nil {
		location = parsed
	}
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, text, location); err == nil {
			return parsed.Format(time.RFC3339)
		}
	}
	return ""
}

func formatExpiryHint(raw, region string) string {
	reset := normalizeResetTime(raw, region)
	if reset == "" {
		return " · 到期 " + raw
	}
	parsed, err := time.Parse(time.RFC3339, reset)
	if err != nil {
		return " · 到期 " + raw
	}
	return " · " + parsed.Format("2006-01-02") + " 到期"
}
