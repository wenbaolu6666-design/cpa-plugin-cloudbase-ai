package cloudbase

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

//go:embed panel.html
var panelHTML []byte

const governanceEffectiveDate = "2026-12-24"

type panelConfigState struct {
	EnvID                 string   `json:"env_id,omitempty"`
	HasAPIKey             bool     `json:"has_api_key"`
	HasAccessToken        bool     `json:"has_access_token"`
	CredentialSource      string   `json:"credential_source"`
	Region                string   `json:"region"`
	BaseURL               string   `json:"base_url,omitempty"`
	Gateway               string   `json:"gateway,omitempty"`
	ModelGroup            string   `json:"model_group"`
	ModelPrefix           string   `json:"model_prefix"`
	ExtraModels           []string `json:"extra_models"`
	AllowCustomBaseURL    bool     `json:"allow_custom_base_url"`
	RequestTimeoutSeconds int      `json:"request_timeout_seconds"`
	Configured            bool     `json:"configured"`
	OAuthRequired         bool     `json:"oauth_required,omitempty"`
	Error                 string   `json:"error,omitempty"`
}

type panelOAuthAccount struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Status      string `json:"status,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type panelModelState struct {
	ID               string   `json:"id"`
	Upstream         string   `json:"upstream"`
	DisplayName      string   `json:"display_name"`
	Description      string   `json:"description"`
	ContextLength    int64    `json:"context_length"`
	InputLimit       int64    `json:"input_limit"`
	OutputLimit      int64    `json:"output_limit"`
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	Tools            bool     `json:"tools"`
	Thinking         bool     `json:"thinking"`
	InGrowthPack     bool     `json:"in_growth_pack"`
}

type panelPhaseState struct {
	ID              string           `json:"id"`
	Label           string           `json:"label"`
	Start           string           `json:"start"`
	End             string           `json:"end"`
	TokenQuota      string           `json:"token_quota"`
	ImageQuota      string           `json:"image_quota"`
	TokenQuotaValue int64            `json:"token_quota_value"`
	ImageQuotaValue int64            `json:"image_quota_value"`
	TextModels      []phaseModelSpec `json:"text_models"`
	ImageModels     []phaseModelSpec `json:"image_models"`
	Current         bool             `json:"current"`
}

type panelGovernanceState struct {
	EffectiveDate string   `json:"effective_date"`
	Active        bool     `json:"active"`
	DaysUntil     int      `json:"days_until"`
	Summary       string   `json:"summary"`
	Allowed       []string `json:"allowed_sources"`
	Denied        string   `json:"denied_sources"`
}

type panelPackState struct {
	Validity       string `json:"validity"`
	CurrentPhase   string `json:"current_phase"`
	PhaseEnd       string `json:"phase_end"`
	DaysToPhaseEnd int    `json:"days_to_phase_end"`
	TokenQuota     string `json:"token_quota"`
	ImageQuota     string `json:"image_quota"`
	QuotaNote      string `json:"quota_note"`
}

type panelOfficialUsageState struct {
	Enabled      bool                 `json:"enabled"`
	Configured   bool                 `json:"configured"`
	CanQuery     bool                 `json:"can_query"`
	Region       string               `json:"region"`
	HasSecretID  bool                 `json:"has_secret_id"`
	HasSecretKey bool                 `json:"has_secret_key"`
	HasWxAppID   bool                 `json:"has_wx_app_id"`
	Error        string               `json:"error,omitempty"`
	Result       *OfficialUsageResult `json:"result,omitempty"`
}

type panelState struct {
	GeneratedAt   string                  `json:"generated_at"`
	Config        panelConfigState        `json:"config"`
	Models        []panelModelState       `json:"models"`
	Phases        []panelPhaseState       `json:"phases"`
	Governance    panelGovernanceState    `json:"governance"`
	Pack          panelPackState          `json:"pack"`
	Usage         usageSnapshot           `json:"usage"`
	OfficialUsage panelOfficialUsageState `json:"official_usage"`
	OAuthAccounts []panelOAuthAccount     `json:"oauth_accounts"`
	Links         map[string]string       `json:"links"`
}

func (p *Plugin) handleManagementRegister(raw []byte) (any, error) {
	if len(raw) > 0 {
		var req pluginapi.ManagementRegistrationRequest
		if json.Unmarshal(raw, &req) == nil {
			p.setPaths(req.BasePath, req.ResourceBasePath)
		}
	}
	managementBase, _ := p.paths()
	return pluginapi.ManagementRegistrationResponse{
		Routes: []pluginapi.ManagementRoute{
			{
				Method:      http.MethodGet,
				Path:        managementBase + "/" + ProviderID + "/api/state",
				Description: "CloudBase AI resource-pack summary, model catalog and local plugin usage",
			},
			{
				Method:      http.MethodPost,
				Path:        managementBase + "/" + ProviderID + "/api/official-usage",
				Description: "Query optional Tencent Cloud AI token and resource-point usage on demand",
			},
		},
		Resources: []pluginapi.ResourceRoute{
			{
				Path:        "/panel",
				Menu:        "云开发 AI 资源包",
				Description: "查看云开发 AI 资源包规则、可用模型和本插件本地请求统计",
			},
		},
	}, nil
}

func (p *Plugin) handleManagementHandle(raw []byte) (any, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return jsonManagementResponse(http.StatusBadRequest, map[string]any{"error": "invalid management request"}), nil
	}
	path := strings.ToLower(strings.TrimSpace(req.Path))
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	path = strings.TrimRight(path, "/")
	managementBase, resourceBase := p.paths()
	statePathRaw := strings.TrimRight(managementBase, "/") + "/" + ProviderID + "/api/state"
	statePath := strings.ToLower(statePathRaw)
	officialUsagePathRaw := strings.TrimRight(managementBase, "/") + "/" + ProviderID + "/api/official-usage"
	officialUsagePath := strings.ToLower(officialUsagePathRaw)
	panelPath := strings.ToLower(strings.TrimRight(resourceBase, "/") + "/panel")
	switch path {
	case statePath:
		if !strings.EqualFold(req.Method, http.MethodGet) {
			return jsonManagementResponse(http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"}), nil
		}
		return p.handlePanelState()
	case officialUsagePath:
		if !strings.EqualFold(req.Method, http.MethodPost) {
			return jsonManagementResponse(http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"}), nil
		}
		return p.handleOfficialUsageQuery(req.Body)
	case panelPath:
		if !strings.EqualFold(req.Method, http.MethodGet) {
			return jsonManagementResponse(http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"}), nil
		}
		headers := http.Header{}
		headers.Set("Content-Type", "text/html; charset=utf-8")
		headers.Set("Cache-Control", "no-store")
		headers.Set("X-Content-Type-Options", "nosniff")
		headers.Set("Referrer-Policy", "no-referrer")
		headers.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'")
		body := string(panelHTML)
		body = strings.ReplaceAll(body, "/v0/management/cloudbase-ai/api/state", statePathRaw)
		body = strings.ReplaceAll(body, "/v0/management/cloudbase-ai/api/official-usage", officialUsagePathRaw)
		return pluginapi.ManagementResponse{StatusCode: http.StatusOK, Headers: headers, Body: []byte(body)}, nil
	default:
		return jsonManagementResponse(http.StatusNotFound, map[string]any{"error": "not found"}), nil
	}
}

func (p *Plugin) handleOfficialUsageQuery(raw []byte) (any, error) {
	var body struct {
		Days int `json:"days"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return jsonManagementResponse(http.StatusBadRequest, map[string]any{"error": "invalid JSON body"}), nil
		}
	}
	result, pluginErr := p.queryOfficialUsage(body.Days)
	if pluginErr != nil {
		status := pluginErr.HTTPStatus
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		return jsonManagementResponse(status, map[string]any{"error": pluginErr.Message, "code": pluginErr.Code}), nil
	}
	return jsonManagementResponse(http.StatusOK, map[string]any{"result": result}), nil
}

func (p *Plugin) handlePanelState() (any, error) {
	state := p.buildPanelState()
	body, err := json.Marshal(state)
	if err != nil {
		return jsonManagementResponse(http.StatusInternalServerError, map[string]any{"error": "unable to encode panel state"}), nil
	}
	headers := http.Header{}
	headers.Set("Content-Type", "application/json; charset=utf-8")
	headers.Set("Cache-Control", "no-store")
	headers.Set("X-Content-Type-Options", "nosniff")
	return pluginapi.ManagementResponse{StatusCode: http.StatusOK, Headers: headers, Body: body}, nil
}

func jsonManagementResponse(status int, value any) pluginapi.ManagementResponse {
	body, err := json.Marshal(value)
	if err != nil {
		status = http.StatusInternalServerError
		body = []byte(`{"error":"unable to encode response"}`)
	}
	headers := http.Header{}
	headers.Set("Content-Type", "application/json; charset=utf-8")
	headers.Set("Cache-Control", "no-store")
	return pluginapi.ManagementResponse{StatusCode: status, Headers: headers, Body: body}
}

func (p *Plugin) buildPanelState() panelState {
	cfg := p.Config()
	now := shanghaiTime(p.now())
	phase := currentPhase(now)

	configState := panelConfigState{
		EnvID:                 cfg.EnvID,
		HasAPIKey:             cfg.APIKey != "",
		HasAccessToken:        cfg.AccessToken != "",
		Region:                cfg.Region,
		BaseURL:               cfg.BaseURL,
		ModelGroup:            cfg.ModelGroup,
		ModelPrefix:           cfg.ModelPrefix,
		ExtraModels:           append([]string{}, cfg.ExtraModels...),
		AllowCustomBaseURL:    cfg.AllowCustomBaseURL,
		RequestTimeoutSeconds: cfg.RequestTimeoutSeconds,
		Configured:            cfg.Configured(),
	}
	_, credentialSource := cfg.Credential()
	configState.CredentialSource = credentialSource
	if gateway, err := cfg.GatewayBase(); err != nil {
		configState.Error = err.Error()
	} else {
		configState.Gateway = gateway
	}
	if !configState.Configured && configState.Error == "" {
		if credentialSource == "none" {
			configState.OAuthRequired = true
			configState.Error = "尚未登录腾讯云账号；请返回插件列表点击「账号授权」"
		} else {
			configState.Error = "尚未配置有效的 env_id 或 base_url"
		}
	}
	if !configState.Configured && credentialSource == "none" && !configState.OAuthRequired {
		configState.OAuthRequired = true
		configState.Error = "尚未登录腾讯云账号；请返回插件列表点击「账号授权」"
	}

	officialUsage := panelOfficialUsageState{
		Enabled:      cfg.OfficialUsageEnabled,
		Configured:   cfg.OfficialUsageSecretID != "" && cfg.OfficialUsageSecretKey != "",
		Region:       cfg.OfficialUsageRegion,
		HasSecretID:  cfg.OfficialUsageSecretID != "",
		HasSecretKey: cfg.OfficialUsageSecretKey != "",
		HasWxAppID:   cfg.OfficialUsageWxAppID != "",
		Result:       p.officialUsageSnapshot(),
	}
	oauthAccounts := p.oauthAccounts()
	if len(oauthAccounts) > 0 && credentialSource == "none" {
		configState.Configured = true
		configState.OAuthRequired = false
		configState.Error = ""
	}
	if officialUsage.Enabled {
		switch {
		case !officialUsage.Configured:
			officialUsage.Error = "已启用官方用量查询，但缺少 official_usage_secret_id 或 official_usage_secret_key"
		case validateEnvID(cfg.EnvID) != nil:
			officialUsage.Error = "官方用量查询需要有效的 env_id"
		case validateUsageRegion(cfg.OfficialUsageRegion) != nil:
			officialUsage.Error = "official_usage_region 格式无效"
		default:
			officialUsage.CanQuery = true
		}
	}

	catalog := catalogModels(cfg)
	models := make([]panelModelState, 0, len(catalog))
	for _, item := range catalog {
		info := modelInfoFor(item)
		state := panelModelState{
			ID:               info.ID,
			Upstream:         info.Name,
			DisplayName:      info.DisplayName,
			Description:      info.Description,
			ContextLength:    info.ContextLength,
			InputLimit:       info.InputTokenLimit,
			OutputLimit:      info.OutputTokenLimit,
			InputModalities:  append([]string{}, info.SupportedInputModalities...),
			OutputModalities: append([]string{}, info.SupportedOutputModalities...),
			InGrowthPack:     !item.Extra,
		}
		if item.Def != nil {
			state.Tools = item.Def.Tools
			state.Thinking = item.Def.Thinking
		}
		models = append(models, state)
	}

	phases := make([]panelPhaseState, 0, len(packPhases))
	for _, spec := range packPhases {
		phases = append(phases, panelPhaseState{
			ID:              spec.ID,
			Label:           spec.Label,
			Start:           spec.Start,
			End:             spec.End,
			TokenQuota:      spec.TokenQuota,
			ImageQuota:      spec.ImageQuota,
			TokenQuotaValue: spec.TokenQuotaValue,
			ImageQuotaValue: spec.ImageQuotaValue,
			TextModels:      spec.TextModels,
			ImageModels:     spec.ImageModels,
			Current:         phase != nil && phase.ID == spec.ID,
		})
	}

	governance := panelGovernanceState{
		EffectiveDate: governanceEffectiveDate,
		Active:        dateKey(now) >= governanceEffectiveDate,
		DaysUntil:     daysUntil(now, governanceEffectiveDate),
		Summary:       "自 2026-12-24 起，平台收紧成长计划 AI 资源包调用来源：仅小程序基础库、小程序调用云函数/云托管（携带真实小程序用户身份）和云开发控制台可以消耗赠送额度。CPA 直连属于非允许来源，不会抵扣成长计划赠送额度；请改用资源点套餐并在控制台启用对应模型，否则调用失败。",
		Allowed: []string{
			"小程序基础库（wx.cloud.extend.AI）",
			"小程序调用云函数 / 云托管（需传递小程序用户身份）",
			"云开发控制台",
		},
		Denied: "第三方 HTTP / Server API Key 直调、Web SDK、AI 工具，以及非小程序发起的云托管请求",
	}

	pack := panelPackState{
		Validity:  "自申请成功之日起 6 个月有效",
		QuotaNote: "总额度来自官方公告；实际剩余量与有效期请以云开发控制台为准，本插件不估算或伪造余额。",
	}
	if phase != nil {
		pack.CurrentPhase = phase.Label
		pack.PhaseEnd = phase.End
		pack.DaysToPhaseEnd = daysUntilInclusive(now, phase.End)
		pack.TokenQuota = phase.TokenQuota
		pack.ImageQuota = phase.ImageQuota
	} else {
		pack.CurrentPhase = "非公告活动期"
		pack.TokenQuota = "以账号为准"
		pack.ImageQuota = "以账号为准"
	}

	return panelState{
		GeneratedAt:   now.Format(time.RFC3339),
		Config:        configState,
		Models:        models,
		Phases:        phases,
		Governance:    governance,
		Pack:          pack,
		Usage:         p.stats.snapshot(),
		OfficialUsage: officialUsage,
		OAuthAccounts: oauthAccounts,
		Links: map[string]string{
			"api_key":    "https://tcb.cloud.tencent.com/dev#/env/apikey",
			"usage":      "https://tcb.cloud.tencent.com/dev#/ai?tab=model-usage",
			"models":     "https://tcb.cloud.tencent.com/dev#/ai?tab=text-aiModel",
			"packages":   "https://tcb.cloud.tencent.com/dev#/env/package-usage/basic",
			"governance": "https://docs.cloudbase.net/ai/ai-inspire-plan-usage-governance",
			"guide":      "https://docs.cloudbase.net/ai/ai-inspire-plan-guide",
			"api_docs":   "https://docs.cloudbase.net/http-api/ai-model/call-llm",
		},
	}
}

func dateKey(t time.Time) string {
	return shanghaiTime(t).Format("2006-01-02")
}

func daysUntil(now time.Time, target string) int {
	parsed, err := time.ParseInLocation("2006-01-02", target, shanghaiLocation)
	if err != nil {
		return 0
	}
	today, err := time.ParseInLocation("2006-01-02", dateKey(now), shanghaiLocation)
	if err != nil {
		return 0
	}
	days := int(parsed.Sub(today).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days
}

func daysUntilInclusive(now time.Time, target string) int {
	parsed, err := time.ParseInLocation("2006-01-02", target, shanghaiLocation)
	if err != nil {
		return 0
	}
	today, err := time.ParseInLocation("2006-01-02", dateKey(now), shanghaiLocation)
	if err != nil {
		return 0
	}
	days := int(parsed.Sub(today).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days + 1
}
