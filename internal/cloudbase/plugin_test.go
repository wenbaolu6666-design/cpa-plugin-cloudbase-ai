package cloudbase

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func configEnvelope(t *testing.T, cfg Config) []byte {
	t.Helper()
	yaml := "env_id: " + cfg.EnvID + "\n" +
		"function_name: " + cfg.FunctionName + "\n" +
		"api_key: " + cfg.APIKey + "\n" +
		"access_token: " + cfg.AccessToken + "\n" +
		"region: " + cfg.Region + "\n" +
		"base_url: " + cfg.BaseURL + "\n" +
		"model_group: " + cfg.ModelGroup + "\n" +
		"model_prefix: " + cfg.ModelPrefix + "\n" +
		"allow_custom_base_url: " + strconv.FormatBool(cfg.AllowCustomBaseURL || cfg.BaseURL != "") + "\n" +
		"request_timeout_seconds: " + jsonNumber(cfg.RequestTimeoutSeconds) + "\n" +
		"official_usage_enabled: " + strconv.FormatBool(cfg.OfficialUsageEnabled) + "\n" +
		"official_usage_secret_id: " + strconv.Quote(cfg.OfficialUsageSecretID) + "\n" +
		"official_usage_secret_key: " + strconv.Quote(cfg.OfficialUsageSecretKey) + "\n" +
		"official_usage_region: " + cfg.OfficialUsageRegion + "\n" +
		"official_usage_wx_app_id: " + strconv.Quote(cfg.OfficialUsageWxAppID) + "\n"
	for _, extra := range cfg.ExtraModels {
		yaml += "extra_models: " + extra + "\n"
	}
	raw, err := json.Marshal(map[string]string{"config_yaml": base64.StdEncoding.EncodeToString([]byte(yaml))})
	if err != nil {
		t.Fatalf("marshal config envelope: %v", err)
	}
	return raw
}

func jsonNumber(value int) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func configuredPlugin(t *testing.T, cfg Config, hostCall HostCallFunc) *Plugin {
	t.Helper()
	p := NewPlugin(hostCall)
	if _, err := p.HandleMethod(pluginabi.MethodPluginRegister, configEnvelope(t, cfg)); err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	return p
}

func TestRegistrationCapabilities(t *testing.T) {
	p := NewPlugin(nil)
	result, err := p.HandleMethod(pluginabi.MethodPluginRegister, configEnvelope(t, DefaultConfig().normalized()))
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	reg, ok := result.(rpcRegistration)
	if !ok {
		t.Fatalf("registration type = %T", result)
	}
	if reg.SchemaVersion != pluginabi.SchemaVersion {
		t.Fatalf("schema version = %d, want %d", reg.SchemaVersion, pluginabi.SchemaVersion)
	}
	if reg.Metadata.Name != "CloudBase OAuth" || reg.Metadata.Author != pluginAuthor || reg.Metadata.Version != Version {
		t.Fatalf("metadata = %#v", reg.Metadata)
	}
	if len(reg.Metadata.ConfigFields) < 7 {
		t.Fatalf("config fields = %#v", reg.Metadata.ConfigFields)
	}
	caps := reg.Capabilities
	if !caps.ModelProvider || !caps.AuthProvider || caps.ModelRouter || !caps.Executor || !caps.ManagementAPI || !caps.QuotaProvider {
		t.Fatalf("capabilities = %#v", caps)
	}
	if caps.ExecutorModelScope != "oauth" {
		t.Fatalf("executor model scope = %q, want oauth", caps.ExecutorModelScope)
	}
	if len(caps.ExecutorInputFormats) != 1 || caps.ExecutorInputFormats[0] != "chat-completions" {
		t.Fatalf("input formats = %#v", caps.ExecutorInputFormats)
	}
}

func TestOAuthProviderDisplayName(t *testing.T) {
	p := NewPlugin(nil)
	result, err := p.HandleMethod(pluginabi.MethodAuthIdentifier, nil)
	if err != nil {
		t.Fatalf("auth identifier: %v", err)
	}
	fields, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("auth identifier type = %T", result)
	}
	entries, ok := fields["entries"].([]pluginapi.AuthProviderEntry)
	if !ok || len(entries) != 1 {
		t.Fatalf("auth entries = %#v", fields["entries"])
	}
	if entries[0].Identifier != ProviderID || entries[0].Name != "CloudBase" {
		t.Fatalf("auth entry = %#v", entries[0])
	}
}

func TestQuotaIdentifierAndDescribe(t *testing.T) {
	p := NewPlugin(nil)
	identifier, err := p.HandleMethod(pluginabi.MethodQuotaIdentifier, nil)
	if err != nil {
		t.Fatalf("quota identifier: %v", err)
	}
	fields, ok := identifier.(map[string]any)
	if !ok || fields["identifier"] != ProviderID {
		t.Fatalf("quota identifier = %#v", identifier)
	}
	description, err := p.HandleMethod(pluginabi.MethodQuotaDescribe, nil)
	if err != nil {
		t.Fatalf("quota describe: %v", err)
	}
	quota, ok := description.(pluginapi.QuotaDescribeResponse)
	if !ok || len(quota.SupportedProviders) != 1 || quota.SupportedProviders[0] != ProviderID || quota.SupportsReset {
		t.Fatalf("quota description = %#v", description)
	}
}

func TestExecutorIdentifier(t *testing.T) {
	p := NewPlugin(nil)
	result, err := p.HandleMethod(pluginabi.MethodExecutorIdentifier, nil)
	if err != nil {
		t.Fatalf("executor identifier: %v", err)
	}
	fields, ok := result.(map[string]any)
	if !ok || fields["identifier"] != ProviderID {
		t.Fatalf("executor identifier = %#v", result)
	}
}

func TestReconfigureResetsStatsOnGatewayChange(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc123"
	cfg.APIKey = "key-1"
	p := configuredPlugin(t, cfg, nil)
	p.stats.recordSuccess("cloudbase/hy4-flash", 1, 2, 3, p.now())
	if got := p.stats.snapshot().Requests; got != 1 {
		t.Fatalf("requests = %d, want 1", got)
	}
	cfg.APIKey = "key-2"
	if _, err := p.HandleMethod(pluginabi.MethodPluginReconfigure, configEnvelope(t, cfg)); err != nil {
		t.Fatalf("reconfigure: %v", err)
	}
	if got := p.stats.snapshot().Requests; got != 0 {
		t.Fatalf("stats not reset after credential change: %d", got)
	}
	if p.Config().APIKey != "key-2" {
		t.Fatalf("credential not updated")
	}
}

func TestReconfigureRejectsMalformedConfigAndKeepsOldState(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc123"
	cfg.APIKey = "key-1"
	p := configuredPlugin(t, cfg, nil)
	p.stats.recordSuccess("cloudbase/hy4-flash", 1, 2, 3, p.now())
	_, err := p.HandleMethod(pluginabi.MethodPluginReconfigure, []byte(`{"config_yaml":"not-base64"}`))
	if err == nil {
		t.Fatal("malformed configuration should be rejected")
	}
	var pluginErr *pluginabi.Error
	if !errors.As(err, &pluginErr) || pluginErr.Code != "invalid_config" {
		t.Fatalf("error = %T %v", err, err)
	}
	if got := p.Config(); got.EnvID != "prod-abc123" || got.APIKey != "key-1" {
		t.Fatalf("old configuration was overwritten: %#v", got)
	}
	if got := p.stats.snapshot().Requests; got != 1 {
		t.Fatalf("stats were unexpectedly reset: %d", got)
	}
}

func TestExcludedModelIsNotRoutedOrExecuted(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-abc123"
	cfg.APIKey = "key-1"
	p := configuredPlugin(t, cfg, nil)
	staticRaw, _ := json.Marshal(pluginapi.StaticModelRequest{
		Host: pluginapi.HostConfigSummary{ExcludedModels: map[string][]string{
			ProviderID: {"cloudbase/hy4", "cloudbase/deepseek*"},
		}},
	})
	if _, err := p.HandleMethod(pluginabi.MethodModelStatic, staticRaw); err != nil {
		t.Fatalf("model static: %v", err)
	}
	routeRaw, _ := json.Marshal(pluginapi.ModelRouteRequest{RequestedModel: "cloudbase/hy4"})
	routeResult, err := p.HandleMethod(pluginabi.MethodModelRoute, routeRaw)
	if err != nil {
		t.Fatalf("model route: %v", err)
	}
	if route := routeResult.(pluginapi.ModelRouteResponse); route.Handled {
		t.Fatalf("excluded model was routed: %#v", route)
	}
	_, err = p.HandleMethod(pluginabi.MethodExecutorExecute, executeRequestNoServer("cloudbase/hy4"))
	if err == nil {
		t.Fatal("excluded model execution should fail")
	}
	var pluginErr *pluginabi.Error
	if !errors.As(err, &pluginErr) || pluginErr.HTTPStatus != 404 || pluginErr.Code != "model_not_found" {
		t.Fatalf("error = %#v", err)
	}
}

func executeRequestNoServer(model string) []byte {
	raw, _ := json.Marshal(executionRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{Model: model, Payload: []byte(`{"messages":[]}`)},
	})
	return raw
}
