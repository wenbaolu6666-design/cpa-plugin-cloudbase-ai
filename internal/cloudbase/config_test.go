package cloudbase

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseConfigUnwrapsHostEnvelope(t *testing.T) {
	yaml := "env_id: prod-abc123\n" +
		"api_key: key-123\n" +
		"region: INTL\n" +
		"model_prefix: cloudbase-ai/\n" +
		"extra_models:\n" +
		"  - glm-5.3\n" +
		"  - deepseek/deepseek-flash\n" +
		"request_timeout_seconds: 900\n"
	wrapper, err := json.Marshal(map[string]string{
		"config_yaml": base64.StdEncoding.EncodeToString([]byte(yaml)),
	})
	if err != nil {
		t.Fatalf("marshal wrapper: %v", err)
	}
	cfg := ParseConfig(wrapper)
	if cfg.EnvID != "prod-abc123" || cfg.APIKey != "key-123" || cfg.Region != "intl" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if cfg.ModelPrefix != "cloudbase-ai" {
		t.Fatalf("model prefix = %q, want cloudbase-ai", cfg.ModelPrefix)
	}
	if len(cfg.ExtraModels) != 2 || cfg.ExtraModels[0] != "glm-5.3" || cfg.ExtraModels[1] != "deepseek/deepseek-flash" {
		t.Fatalf("extra models = %#v", cfg.ExtraModels)
	}
	if cfg.RequestTimeoutSeconds != 900 {
		t.Fatalf("timeout = %d, want 900", cfg.RequestTimeoutSeconds)
	}
}

func TestParseConfigJSONObjectAndDefaults(t *testing.T) {
	raw := []byte(`{"config":{"env_id":"prod-json","api_key":"json-key","model_prefix":""}}`)
	cfg := ParseConfig(raw)
	if cfg.EnvID != "prod-json" || cfg.APIKey != "json-key" {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if cfg.ModelPrefix != "" {
		t.Fatalf("explicit empty model_prefix should stay empty, got %q", cfg.ModelPrefix)
	}
	if cfg.Region != "cn" || cfg.RequestTimeoutSeconds != 600 || cfg.FunctionName != defaultFunctionName {
		t.Fatalf("defaults not applied: %#v", cfg)
	}
}

func TestParseConfigRawYAMLAndQuotes(t *testing.T) {
	raw := []byte("api_key: \"abc # not-a-comment\"\r\n" +
		"access_token: 'single ''quoted'''\r\n" +
		"extra_models: [glm-5.3, cloudbase/hy4-flash, glm-5.3]\r\n")
	cfg := ParseConfig(raw)
	if cfg.APIKey != "abc # not-a-comment" {
		t.Fatalf("api key = %q", cfg.APIKey)
	}
	if cfg.AccessToken != "single 'quoted'" {
		t.Fatalf("access token = %q", cfg.AccessToken)
	}
	if len(cfg.ExtraModels) != 2 || cfg.ExtraModels[0] != "glm-5.3" || cfg.ExtraModels[1] != "hy4-flash" {
		t.Fatalf("extra models = %#v", cfg.ExtraModels)
	}
}

func TestParseConfigYAMLEdgeCases(t *testing.T) {
	raw := []byte("model_prefix:\n" +
		"api_key: \"abc\" # trailing comment\n" +
		"access_token: null\n" +
		"extra_models: ~\n" +
		"allow_custom_base_url: true\n" +
		"request_timeout_seconds: 99999999\n")
	cfg := ParseConfig(raw)
	if cfg.ModelPrefix != "" {
		t.Fatalf("empty model_prefix should clear default, got %q", cfg.ModelPrefix)
	}
	if cfg.APIKey != "abc" {
		t.Fatalf("quoted value + comment parse = %q", cfg.APIKey)
	}
	if cfg.AccessToken != "" {
		t.Fatalf("null access_token = %q, want empty", cfg.AccessToken)
	}
	if len(cfg.ExtraModels) != 0 {
		t.Fatalf("null extra_models = %#v, want empty", cfg.ExtraModels)
	}
	if !cfg.AllowCustomBaseURL {
		t.Fatal("allow_custom_base_url did not parse")
	}
	if cfg.RequestTimeoutSeconds != maxTimeoutSeconds {
		t.Fatalf("timeout = %d, want capped %d", cfg.RequestTimeoutSeconds, maxTimeoutSeconds)
	}

	emptyWrapper := []byte(`{"config_yaml":""}`)
	if got := ParseConfig(emptyWrapper); got.EnvID != "" || got.ModelPrefix != defaultModelPrefix {
		t.Fatalf("empty config_yaml should yield defaults, got %#v", got)
	}
	if _, err := parseConfig([]byte(`{"config_yaml":"not-base64"}`)); err == nil {
		t.Fatal("invalid config_yaml should fail strict parsing")
	}
	if _, err := parseConfig([]byte(`{"config_yaml":`)); err == nil {
		t.Fatal("malformed JSON wrapper should fail strict parsing")
	}
}

func TestConfigGatewayEndpoints(t *testing.T) {
	cfg := DefaultConfig().normalized()
	cfg.EnvID = "prod-abc123"
	cfg.APIKey = "key"
	endpoint, err := cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("cn endpoint: %v", err)
	}
	want := "https://prod-abc123.api.tcloudbasegateway.com/v1/ai/cloudbase/chat/completions"
	if endpoint != want {
		t.Fatalf("endpoint = %q, want %q", endpoint, want)
	}

	cfg.Region = "intl"
	endpoint, err = cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("intl endpoint: %v", err)
	}
	want = "https://prod-abc123.api.intl.tcloudbasegateway.com/v1/ai/cloudbase/chat/completions"
	if endpoint != want {
		t.Fatalf("endpoint = %q, want %q", endpoint, want)
	}

	cfg.BaseURL = "https://gateway.example.com/v1/ai/cloudbase"
	cfg.AllowCustomBaseURL = true
	endpoint, err = cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("base path endpoint: %v", err)
	}
	if endpoint != "https://gateway.example.com/v1/ai/cloudbase/chat/completions" {
		t.Fatalf("base path endpoint = %q", endpoint)
	}
	cfg.ModelGroup = "mygroup"
	endpoint, err = cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("replace base path group endpoint: %v", err)
	}
	if endpoint != "https://gateway.example.com/v1/ai/mygroup/chat/completions" {
		t.Fatalf("replace base path group endpoint = %q", endpoint)
	}

	cfg.BaseURL = "https://gateway.example.com/custom"
	cfg.ModelGroup = defaultModelGroup
	endpoint, err = cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("custom base endpoint: %v", err)
	}
	if endpoint != "https://gateway.example.com/custom/v1/ai/cloudbase/chat/completions" {
		t.Fatalf("custom endpoint = %q", endpoint)
	}

	cfg.BaseURL = ""
	cfg.AllowCustomBaseURL = false
	cfg.Region = "cn"
	cfg.ModelGroup = "mygroup"
	endpoint, err = cfg.CompletionEndpoint()
	if err != nil {
		t.Fatalf("custom model group endpoint: %v", err)
	}
	if endpoint != "https://prod-abc123.api.tcloudbasegateway.com/v1/ai/mygroup/chat/completions" {
		t.Fatalf("custom model group endpoint = %q", endpoint)
	}
	cfg.ModelGroup = "bad/group"
	if _, err := cfg.CompletionEndpoint(); err == nil {
		t.Fatal("model_group with slash should be rejected")
	}
	cfg.BaseURL = ""
	cfg.AllowCustomBaseURL = false
	cfg.Region = "cn"
	functionEndpoint, err := cfg.FunctionEndpoint()
	if err != nil {
		t.Fatalf("function endpoint: %v", err)
	}
	if functionEndpoint != "https://prod-abc123.api.tcloudbasegateway.com/v1/functions/aiProxy" {
		t.Fatalf("function endpoint = %q", functionEndpoint)
	}
	cfg.FunctionName = ""
	if endpoint, err := cfg.FunctionEndpoint(); err != nil || endpoint != "" {
		t.Fatalf("disabled function endpoint = %q err=%v", endpoint, err)
	}
	cfg.FunctionName = "bad/name"
	if _, err := cfg.FunctionEndpoint(); err == nil {
		t.Fatal("invalid function_name should be rejected")
	}
}

func TestConfigBaseURLValidation(t *testing.T) {
	cases := []struct {
		name        string
		baseURL     string
		allowCustom bool
		wantError   bool
	}{
		{name: "official cn", baseURL: "https://prod-abc.api.tcloudbasegateway.com", wantError: false},
		{name: "official intl", baseURL: "https://prod-abc.api.intl.tcloudbasegateway.com", wantError: false},
		{name: "custom https rejected by default", baseURL: "https://gateway.example.com", wantError: true},
		{name: "custom https opt in", baseURL: "https://gateway.example.com", allowCustom: true, wantError: false},
		{name: "loopback http rejected by default", baseURL: "http://127.0.0.1:18080", wantError: true},
		{name: "loopback http opt in", baseURL: "http://127.0.0.1:18080", allowCustom: true, wantError: false},
		{name: "localhost http opt in", baseURL: "http://localhost:18080/api", allowCustom: true, wantError: false},
		{name: "remote http rejected", baseURL: "http://gateway.example.com", allowCustom: true, wantError: true},
		{name: "official custom port rejected", baseURL: "https://prod-abc.api.tcloudbasegateway.com:8443", wantError: true},
		{name: "user info", baseURL: "https://user:pass@gateway.example.com", allowCustom: true, wantError: true},
		{name: "query", baseURL: "https://gateway.example.com?x=1", allowCustom: true, wantError: true},
		{name: "fragment", baseURL: "https://gateway.example.com#frag", allowCustom: true, wantError: true},
		{name: "missing host", baseURL: "https:///path", allowCustom: true, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.BaseURL = tc.baseURL
			cfg.AllowCustomBaseURL = tc.allowCustom
			_, err := cfg.GatewayBase()
			if (err != nil) != tc.wantError {
				t.Fatalf("GatewayBase(%q) error = %v, wantError %v", tc.baseURL, err, tc.wantError)
			}
		})
	}
}

func TestConfigEnvIDValidation(t *testing.T) {
	valid := []string{"prod-abc123", "cloud1-123", "A1", "a-b-c"}
	for _, id := range valid {
		cfg := DefaultConfig()
		cfg.EnvID = id
		if _, err := cfg.GatewayBase(); err != nil {
			t.Fatalf("env_id %q unexpectedly rejected: %v", id, err)
		}
	}
	invalid := []string{"", "prod.example.com", "prod/env", "prod env", "-prod", "prod-", strings.Repeat("a", 65)}
	for _, id := range invalid {
		cfg := DefaultConfig()
		cfg.EnvID = id
		if _, err := cfg.GatewayBase(); err == nil {
			t.Fatalf("env_id %q should be rejected", id)
		}
	}
}

func TestConfigCredentialPreference(t *testing.T) {
	cfg := DefaultConfig()
	if token, source := cfg.Credential(); token != "" || source != "none" {
		t.Fatalf("empty credential = %q/%q", token, source)
	}
	cfg.AccessToken = "access-token"
	if token, source := cfg.Credential(); token != "access-token" || source != "access_token" {
		t.Fatalf("access credential = %q/%q", token, source)
	}
	cfg.APIKey = "api-key"
	if token, source := cfg.Credential(); token != "api-key" || source != "api_key" {
		t.Fatalf("api credential = %q/%q", token, source)
	}
}
