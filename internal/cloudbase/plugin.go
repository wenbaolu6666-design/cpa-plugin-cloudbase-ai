package cloudbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

const (
	ProviderID   = "cloudbase-ai"
	InstallID    = "cloudbase-oauth"
	PluginName   = "CloudBase OAuth"
	pluginRepo   = "https://github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai"
	pluginLogo   = "https://raw.githubusercontent.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/main/assets/logo.svg"
	pluginAuthor = "wenbaolu6666-design"
)

// Version is overridden at build time through -ldflags -X.
var Version = "0.2.11-test.429-backoff.1"

// HostCallFunc invokes a CPA host callback and returns its raw JSON envelope.
type HostCallFunc func(method string, payload []byte) ([]byte, error)

type rpcRegistration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  rpcCapabilities    `json:"capabilities"`
}

type rpcCapabilities struct {
	ModelProvider         bool                         `json:"model_provider"`
	AuthProvider          bool                         `json:"auth_provider"`
	ModelRouter           bool                         `json:"model_router"`
	Executor              bool                         `json:"executor"`
	ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope,omitempty"`
	ExecutorInputFormats  []string                     `json:"executor_input_formats,omitempty"`
	ExecutorOutputFormats []string                     `json:"executor_output_formats,omitempty"`
	ManagementAPI         bool                         `json:"management_api"`
	QuotaProvider         bool                         `json:"quota_provider"`
}

type rpcExecutorStreamResponse struct {
	Headers http.Header `json:"headers,omitempty"`
}

type Plugin struct {
	ctx    context.Context
	cancel context.CancelFunc

	lifecycleMu sync.Mutex
	quiescing   bool
	streamWG    sync.WaitGroup

	hostMu   sync.RWMutex
	hostCall HostCallFunc

	excludedMu    sync.RWMutex
	excludedRules []string

	pathMu           sync.RWMutex
	managementBase   string
	resourceBasePath string

	cfgMu sync.RWMutex
	cfg   Config

	stats         *usageStats
	nowFn         func() time.Time
	backoffWaitFn func(ctx context.Context, wait time.Duration, attempt int) bool
	client        *http.Client

	usageEndpoint   string
	officialUsageMu sync.RWMutex
	officialUsage   *OfficialUsageResult

	oauthEndpoint         string
	oauthRefreshEndpoint  string
	oauthAuthBaseOverride string
	envAPIEndpoint        string
	oauthMu               sync.Mutex
	oauthLogins           map[string]*oauthLoginSession
	oauthRefreshMu        sync.Mutex
	oauthRefreshes        map[string]*oauthRefreshFlight
	oauthRecent           map[string]recentOAuthRefresh
}

func NewPlugin(hostCall HostCallFunc) *Plugin {
	ctx, cancel := context.WithCancel(context.Background())
	var transport http.RoundTripper = http.DefaultTransport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		cloned := base.Clone()
		cloned.MaxIdleConns = 64
		cloned.MaxIdleConnsPerHost = 16
		cloned.IdleConnTimeout = 90 * time.Second
		transport = cloned
	}
	return &Plugin{
		ctx:            ctx,
		cancel:         cancel,
		hostCall:       hostCall,
		cfg:            DefaultConfig(),
		stats:          newUsageStats(),
		nowFn:          time.Now,
		usageEndpoint:  tcbAPIEndpoint,
		oauthLogins:    make(map[string]*oauthLoginSession),
		oauthRefreshes: make(map[string]*oauthRefreshFlight),
		oauthRecent:    make(map[string]recentOAuthRefresh),
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (p *Plugin) SetHostCall(fn HostCallFunc) {
	p.hostMu.Lock()
	p.hostCall = fn
	p.hostMu.Unlock()
}

func (p *Plugin) Config() Config {
	p.cfgMu.RLock()
	defer p.cfgMu.RUnlock()
	cfg := p.cfg
	cfg.ExtraModels = append([]string(nil), p.cfg.ExtraModels...)
	return cfg
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *Plugin) HandleMethod(method string, raw []byte) (any, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure, "plugin.reload":
		if err := p.reconfigure(raw); err != nil {
			return nil, err
		}
		return p.registration(), nil
	case pluginabi.MethodPluginQuiesce:
		p.quiesce()
		return map[string]any{"quiesced": true}, nil
	case pluginabi.MethodPluginShutdown:
		p.shutdown()
		return map[string]any{"shutdown": true}, nil
	case pluginabi.MethodModelStatic:
		return p.handleModelStatic(raw)
	case pluginabi.MethodModelForAuth:
		return p.modelsForOAuth(raw)
	case pluginabi.MethodModelRoute:
		return p.handleModelRoute(raw)
	case pluginabi.MethodAuthIdentifier:
		return map[string]any{
			"identifier":           ProviderID,
			"identifiers":          []string{ProviderID},
			"credential_providers": []string{ProviderID},
			"entries": []pluginapi.AuthProviderEntry{{
				Identifier: ProviderID,
				Name:       "CloudBase",
				Logo:       pluginLogo,
			}},
		}, nil
	case pluginabi.MethodAuthParse:
		return p.parseOAuthAuth(raw)
	case pluginabi.MethodAuthLoginStart:
		return p.startOAuthLogin(raw)
	case pluginabi.MethodAuthLoginPoll:
		return p.pollOAuthLogin(raw)
	case pluginabi.MethodAuthRefresh:
		return p.refreshOAuthAuth(raw)
	case pluginabi.MethodExecutorIdentifier, pluginabi.MethodQuotaIdentifier:
		return map[string]any{
			"identifier":           ProviderID,
			"identifiers":          []string{ProviderID},
			"credential_providers": []string{ProviderID},
		}, nil
	case pluginabi.MethodQuotaDescribe:
		return pluginapi.QuotaDescribeResponse{SupportedProviders: []string{ProviderID}, DisplayName: "CloudBase AI 用量", SupportsReset: false}, nil
	case pluginabi.MethodQuotaFetch:
		return p.fetchQuota(raw)
	case pluginabi.MethodExecutorExecute:
		if !p.beginRequest() {
			return nil, pluginabi.NewError("plugin_quiesced", "CloudBase AI plugin is quiescing", http.StatusServiceUnavailable)
		}
		return p.handleExecute(raw)
	case pluginabi.MethodExecutorExecuteStream:
		if !p.beginRequest() {
			return nil, pluginabi.NewError("plugin_quiesced", "CloudBase AI plugin is quiescing", http.StatusServiceUnavailable)
		}
		return p.handleExecuteStream(raw)
	case pluginabi.MethodExecutorCountTokens:
		return nil, pluginabi.NewError("not_implemented", "CloudBase AI token counting is unavailable in this build", http.StatusNotImplemented)
	case pluginabi.MethodExecutorHTTPRequest:
		return nil, pluginabi.NewError("not_implemented", "CloudBase AI direct HTTP bridging is unavailable in this build", http.StatusNotImplemented)
	case pluginabi.MethodManagementRegister:
		return p.handleManagementRegister(raw)
	case pluginabi.MethodManagementHandle:
		return p.handleManagementHandle(raw)
	default:
		return nil, fmt.Errorf("unsupported method: %s", method)
	}
}

func (p *Plugin) beginRequest() bool {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	return !p.quiescing
}

func (p *Plugin) quiesce() {
	p.lifecycleMu.Lock()
	p.quiescing = true
	p.lifecycleMu.Unlock()
	p.closeOAuthLogins()
}

func (p *Plugin) shutdown() {
	p.quiesce()
	p.cancel()
	p.streamWG.Wait()
}

func (p *Plugin) startTrackedStream(run func()) bool {
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()
	if p.quiescing {
		return false
	}
	p.streamWG.Add(1)
	go func() {
		defer p.streamWG.Done()
		run()
	}()
	return true
}

func (p *Plugin) setExcludedRules(rules []string) {
	p.excludedMu.Lock()
	p.excludedRules = append([]string(nil), rules...)
	p.excludedMu.Unlock()
}

func (p *Plugin) isExcludedModel(model catalogModel) bool {
	p.excludedMu.RLock()
	rules := append([]string(nil), p.excludedRules...)
	p.excludedMu.RUnlock()
	return matchesAnyRule(model.ExposedID, model.UpstreamID, rules)
}

func (p *Plugin) setPaths(managementBase, resourceBase string) {
	p.pathMu.Lock()
	if base := strings.TrimRight(strings.TrimSpace(managementBase), "/"); base != "" {
		p.managementBase = base
	}
	if resource := strings.TrimRight(strings.TrimSpace(resourceBase), "/"); resource != "" {
		p.resourceBasePath = resource
	}
	p.pathMu.Unlock()
}

func (p *Plugin) paths() (string, string) {
	p.pathMu.RLock()
	defer p.pathMu.RUnlock()
	base := p.managementBase
	if base == "" {
		base = "/v0/management"
	}
	resource := p.resourceBasePath
	if resource == "" {
		resource = "/v0/resource/plugins/" + InstallID
	}
	return base, resource
}

func (p *Plugin) reconfigure(raw []byte) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		return pluginabi.NewError("invalid_config", "invalid CloudBase AI plugin configuration: "+err.Error(), http.StatusBadRequest)
	}
	cfg = cfg.normalized()
	p.cfgMu.Lock()
	old := p.cfg
	oldToken, _ := old.Credential()
	newToken, _ := cfg.Credential()
	resetStats := old.EnvID != cfg.EnvID || old.BaseURL != cfg.BaseURL || old.Region != cfg.Region ||
		old.ModelGroup != cfg.ModelGroup || old.ModelPrefix != cfg.ModelPrefix || oldToken != newToken
	usageChanged := old.OfficialUsageEnabled != cfg.OfficialUsageEnabled ||
		old.OfficialUsageSecretID != cfg.OfficialUsageSecretID ||
		old.OfficialUsageSecretKey != cfg.OfficialUsageSecretKey ||
		old.OfficialUsageRegion != cfg.OfficialUsageRegion ||
		old.OfficialUsageWxAppID != cfg.OfficialUsageWxAppID
	p.cfg = cfg
	p.cfgMu.Unlock()
	if resetStats {
		p.stats.reset()
	}
	if usageChanged || old.EnvID != cfg.EnvID {
		p.clearOfficialUsage()
	}
	p.setExcludedRules(nil)
	return nil
}

func (p *Plugin) registration() rpcRegistration {
	return rpcRegistration{
		SchemaVersion: pluginabi.SchemaVersion,
		Metadata: pluginapi.Metadata{
			Name:             PluginName,
			Version:          Version,
			Author:           pluginAuthor,
			GitHubRepository: pluginRepo,
			Logo:             pluginLogo,
			ConfigFields:     pluginConfigFields(),
		},
		Capabilities: rpcCapabilities{
			ModelProvider:         true,
			AuthProvider:          true,
			ModelRouter:           false,
			Executor:              true,
			ExecutorModelScope:    pluginapi.ExecutorModelScopeOAuth,
			ExecutorInputFormats:  []string{"chat-completions"},
			ExecutorOutputFormats: []string{"chat-completions"},
			ManagementAPI:         true,
			QuotaProvider:         true,
		},
	}
}

func pluginConfigFields() []pluginapi.ConfigField {
	return []pluginapi.ConfigField{
		{
			Name:        "env_id",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "可选：指定云开发环境 ID；留空时在账号授权后自动读取账号下的环境列表",
		},
		{
			Name:        "function_name",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     defaultFunctionName,
			Description: "OAuth 账号调用的 CloudBase 事件云函数名，默认 aiProxy（未配置 stream_function_url 时使用）",
		},
		{
			Name:        "stream_function_url",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "可选：CloudBase HTTP 云函数（aiProxyStream）的完整 HTTPS 地址；配置后优先走真 SSE 流式透传并保留真实上游报错与缓存统计",
		},
		{
			Name:        "region",
			Type:        pluginapi.ConfigFieldTypeEnum,
			Default:     "cn",
			EnumValues:  []string{"cn", "intl"},
			Description: "网关区域：cn 为国内地域，intl 为海外地域",
		},
		{
			Name:        "model_group",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     defaultModelGroup,
			Description: "CloudBase AI 模型分组，默认 cloudbase；旧分组 hunyuan-v3 已随 hy3 下线",
		},
		{
			Name:        "model_prefix",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     defaultModelPrefix,
			Description: "对外模型前缀；默认 cloudbase（显示为 cloudbase/hy4-flash），留空则使用原始模型 ID",
		},
		{
			Name:        "extra_models",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "可选：额外 CloudBase 模型 ID，多个用英文逗号分隔；需要资源点套餐并在控制台启用",
		},
		{
			Name:        "base_url",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "可选：自定义网关地址；默认按 env_id 与 region 生成，默认仅允许官方 CloudBase 网关域名",
		},
		{
			Name:        "allow_custom_base_url",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Default:     false,
			Description: "高级选项：允许非官方 base_url 或 http 回环测试地址；开启前请确认不会泄露凭据",
		},
		{
			Name:        "request_timeout_seconds",
			Type:        pluginapi.ConfigFieldTypeInteger,
			Default:     defaultTimeoutSeconds,
			Description: "单次上游请求超时秒数，默认 600",
		},
		{
			Name:        "official_usage_enabled",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Default:     false,
			Description: "可选：启用腾讯云官方用量查询（需只读 SecretId/SecretKey；只在面板点击查询时调用，不会自动请求）",
		},
		{
			Name:        "official_usage_secret_id",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "腾讯云只读 CAM 子账号 SecretId（仅授予 tcb:DescribeCurveData / DescribeCreditsUsage / DescribeEnvAccountCircle）",
		},
		{
			Name:        "official_usage_secret_key",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "腾讯云只读 CAM 子账号 SecretKey（请使用最小权限子账号，不要使用主账号密钥）",
		},
		{
			Name:        "official_usage_region",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     defaultUsageRegion,
			Description: "云开发环境地域，必须与实际环境一致，如 ap-shanghai、ap-guangzhou、ap-beijing",
		},
		{
			Name:        "official_usage_wx_app_id",
			Type:        pluginapi.ConfigFieldTypeString,
			Default:     "",
			Description: "可选：微信云开发环境的小程序 AppID（DescribeCurveData 部分指标可能要求）",
		},
	}
}

func (p *Plugin) handleModelStatic(raw []byte) (any, error) {
	var req pluginapi.StaticModelRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, pluginabi.NewError("invalid_request", "invalid static model request: "+err.Error(), http.StatusBadRequest)
		}
	}
	cfg := p.Config()
	rules := exclusionRules(req.Host)
	p.setExcludedRules(rules)
	if !cfg.Configured() {
		return pluginapi.ModelResponse{Provider: ProviderID, Models: []pluginapi.ModelInfo{}}, nil
	}
	return pluginapi.ModelResponse{
		Provider: ProviderID,
		Models:   staticModelsFor(cfg, rules),
	}, nil
}

func (p *Plugin) handleModelRoute(raw []byte) (any, error) {
	var req pluginapi.ModelRouteRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, pluginabi.NewError("invalid_request", "invalid model route request: "+err.Error(), http.StatusBadRequest)
		}
	}
	model, ok := matchExposedModel(req.RequestedModel, p.Config())
	if !ok || p.isExcludedModel(model) {
		return pluginapi.ModelRouteResponse{Handled: false}, nil
	}
	return pluginapi.ModelRouteResponse{
		Handled:    true,
		TargetKind: pluginapi.ModelRouteTargetSelf,
		Reason:     "cloudbase-ai static model",
	}, nil
}

func (p *Plugin) callHost(method string, payload any) error {
	p.hostMu.RLock()
	fn := p.hostCall
	p.hostMu.RUnlock()
	if fn == nil {
		return errors.New("CPA host callback unavailable")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	reply, err := fn(method, raw)
	if err != nil {
		return err
	}
	if len(reply) == 0 {
		return nil
	}
	var envelope pluginabi.Envelope
	if json.Unmarshal(reply, &envelope) == nil && !envelope.OK {
		if envelope.Error != nil && envelope.Error.Message != "" {
			return envelope.Error
		}
		return errors.New("CPA host rejected callback")
	}
	return nil
}

func (p *Plugin) emitStreamChunk(streamID string, payload []byte) error {
	return p.callHost(pluginabi.MethodHostStreamEmit, map[string]any{
		"stream_id": streamID,
		"payload":   payload,
	})
}

func (p *Plugin) closeStream(streamID string, streamErr *pluginabi.Error) error {
	req := map[string]any{"stream_id": streamID}
	if streamErr != nil {
		req["error"] = streamErr.Message
		req["error_detail"] = streamErr
	}
	return p.callHost(pluginabi.MethodHostStreamClose, req)
}
