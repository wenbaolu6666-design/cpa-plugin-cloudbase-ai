package cloudbase

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	defaultRegion         = "cn"
	defaultModelGroup     = "cloudbase"
	defaultModelPrefix    = "cloudbase"
	defaultFunctionName   = "aiProxy"
	defaultTimeoutSeconds = 600
	maxTimeoutSeconds     = 86400
	defaultUsageRegion    = "ap-shanghai"
)

var (
	envIDPattern        = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	modelGroupPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	regionPattern       = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	functionNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,58}[A-Za-z0-9]$`)
)

// Config holds plugin-owned settings under plugins.configs.cloudbase-ai.
type Config struct {
	EnvID                  string
	APIKey                 string
	AccessToken            string
	Region                 string
	BaseURL                string
	FunctionName           string
	StreamFunctionURL      string
	ModelGroup             string
	ModelPrefix            string
	ExtraModels            []string
	AllowCustomBaseURL     bool
	RequestTimeoutSeconds  int
	OfficialUsageEnabled   bool
	OfficialUsageSecretID  string
	OfficialUsageSecretKey string
	OfficialUsageRegion    string
	OfficialUsageWxAppID   string
	runtimeSecrets         []string
	runtimeToken           string
}

// DefaultConfig returns the documented defaults.
func DefaultConfig() Config {
	return Config{
		Region:                defaultRegion,
		ModelGroup:            defaultModelGroup,
		ModelPrefix:           defaultModelPrefix,
		FunctionName:          defaultFunctionName,
		RequestTimeoutSeconds: defaultTimeoutSeconds,
		OfficialUsageRegion:   defaultUsageRegion,
	}
}

// normalized returns a defensive, whitespace-normalized copy.
func (c Config) normalized() Config {
	c.EnvID = strings.TrimSpace(c.EnvID)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.AccessToken = strings.TrimSpace(c.AccessToken)
	c.Region = strings.ToLower(strings.TrimSpace(c.Region))
	if c.Region == "" {
		c.Region = defaultRegion
	}
	c.BaseURL = strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	c.FunctionName = strings.TrimSpace(c.FunctionName)
	c.StreamFunctionURL = strings.TrimSpace(c.StreamFunctionURL)
	c.ModelGroup = strings.Trim(strings.TrimSpace(c.ModelGroup), "/")
	if c.ModelGroup == "" {
		c.ModelGroup = defaultModelGroup
	}
	c.ModelPrefix = strings.Trim(strings.TrimSpace(c.ModelPrefix), "/")
	c.ExtraModels = cleanExtraModels(c.ModelPrefix, c.ExtraModels)
	if c.RequestTimeoutSeconds <= 0 {
		c.RequestTimeoutSeconds = defaultTimeoutSeconds
	}
	if c.RequestTimeoutSeconds > maxTimeoutSeconds {
		c.RequestTimeoutSeconds = maxTimeoutSeconds
	}
	c.OfficialUsageSecretID = strings.TrimSpace(c.OfficialUsageSecretID)
	c.OfficialUsageSecretKey = strings.TrimSpace(c.OfficialUsageSecretKey)
	c.OfficialUsageRegion = strings.ToLower(strings.TrimSpace(c.OfficialUsageRegion))
	if c.OfficialUsageRegion == "" {
		c.OfficialUsageRegion = defaultUsageRegion
	}
	c.OfficialUsageWxAppID = strings.TrimSpace(c.OfficialUsageWxAppID)
	return c
}

// ParseConfig reads flat YAML or JSON configuration. Invalid input falls back
// to defaults; lifecycle updates use parseConfig so malformed payloads keep
// the previous configuration instead of silently wiping it.
func ParseConfig(raw []byte) Config {
	cfg, err := parseConfig(raw)
	if err != nil {
		return DefaultConfig().normalized()
	}
	return cfg
}

func parseConfig(raw []byte) (Config, error) {
	cfg := DefaultConfig()
	payload, err := unwrapPluginConfig(raw)
	if err != nil {
		return cfg.normalized(), err
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return cfg.normalized(), nil
	}
	trimmed := bytes.TrimSpace(payload)
	if trimmed[0] == '{' {
		var obj map[string]any
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return cfg.normalized(), fmt.Errorf("invalid JSON configuration: %w", err)
		}
		for key, value := range obj {
			applyConfigValue(&cfg, strings.ToLower(strings.TrimSpace(key)), configValueString(value))
		}
		return cfg.normalized(), nil
	}
	text := strings.ReplaceAll(string(payload), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	currentListKey := ""
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "-") {
			item := strings.TrimSpace(strings.TrimPrefix(line, "-"))
			if currentListKey == "extra_models" && item != "" {
				scalar, isNull := parseYAMLScalar(item)
				if !isNull && scalar != "" {
					cfg.ExtraModels = append(cfg.ExtraModels, scalar)
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		currentListKey = ""
		if value == "" {
			if key == "extra_models" {
				currentListKey = key
				continue
			}
			applyConfigValue(&cfg, key, "")
			continue
		}
		scalar, isNull := parseYAMLScalar(value)
		if isNull {
			scalar = ""
		}
		applyConfigValue(&cfg, key, scalar)
	}
	return cfg.normalized(), nil
}

// unwrapPluginConfig accepts the host's lifecycle envelope as well as raw YAML/JSON.
func unwrapPluginConfig(raw []byte) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if trimmed[0] != '{' {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, fmt.Errorf("invalid JSON configuration wrapper: %w", err)
	}
	if rawYAML, ok := fields["config_yaml"]; ok {
		if bytes.Equal(bytes.TrimSpace(rawYAML), []byte("null")) {
			return nil, nil
		}
		var yamlBytes []byte
		if err := json.Unmarshal(rawYAML, &yamlBytes); err == nil {
			return yamlBytes, nil
		}
		var yamlText string
		if err := json.Unmarshal(rawYAML, &yamlText); err == nil {
			if strings.TrimSpace(yamlText) == "" {
				return nil, nil
			}
			if strings.ContainsAny(yamlText, ":\n\r") {
				return []byte(yamlText), nil
			}
			return nil, fmt.Errorf("config_yaml is neither base64 nor YAML text")
		}
		return nil, fmt.Errorf("config_yaml must be a base64 string or YAML text")
	}
	if rawConfig, ok := fields["config"]; ok {
		trimmedConfig := bytes.TrimSpace(rawConfig)
		if len(trimmedConfig) == 0 || bytes.Equal(trimmedConfig, []byte("null")) {
			return nil, nil
		}
		if trimmedConfig[0] != '{' {
			return nil, fmt.Errorf("config must be a JSON object")
		}
		var obj map[string]any
		if err := json.Unmarshal(trimmedConfig, &obj); err != nil {
			return nil, fmt.Errorf("invalid config object: %w", err)
		}
		encoded, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}
		return encoded, nil
	}
	return raw, nil
}

func applyConfigValue(cfg *Config, key, value string) {
	if cfg == nil {
		return
	}
	switch key {
	case "env_id":
		cfg.EnvID = strings.TrimSpace(value)
	case "api_key", "server_api_key":
		cfg.APIKey = strings.TrimSpace(value)
	case "access_token":
		cfg.AccessToken = strings.TrimSpace(value)
	case "region":
		cfg.Region = strings.ToLower(strings.TrimSpace(value))
	case "base_url":
		cfg.BaseURL = strings.TrimRight(strings.TrimSpace(value), "/")
	case "function_name":
		cfg.FunctionName = strings.TrimSpace(value)
	case "stream_function_url":
		cfg.StreamFunctionURL = strings.TrimSpace(value)
	case "model_group":
		cfg.ModelGroup = strings.Trim(strings.TrimSpace(value), "/")
	case "model_prefix":
		cfg.ModelPrefix = strings.Trim(strings.TrimSpace(value), "/")
	case "extra_models":
		cfg.ExtraModels = append(cfg.ExtraModels, splitModelList(value)...)
	case "allow_custom_base_url":
		cfg.AllowCustomBaseURL = parseBoolValue(value, cfg.AllowCustomBaseURL)
	case "request_timeout_seconds":
		if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n > 0 {
			cfg.RequestTimeoutSeconds = n
		}
	case "official_usage_enabled":
		cfg.OfficialUsageEnabled = parseBoolValue(value, cfg.OfficialUsageEnabled)
	case "official_usage_secret_id":
		cfg.OfficialUsageSecretID = strings.TrimSpace(value)
	case "official_usage_secret_key":
		cfg.OfficialUsageSecretKey = strings.TrimSpace(value)
	case "official_usage_region":
		cfg.OfficialUsageRegion = strings.ToLower(strings.TrimSpace(value))
	case "official_usage_wx_app_id":
		cfg.OfficialUsageWxAppID = strings.TrimSpace(value)
	}
}

func configValueString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, configValueString(item))
		}
		return strings.Join(parts, ",")
	default:
		encoded, _ := json.Marshal(v)
		return string(encoded)
	}
}

func parseYAMLScalar(raw string) (value string, isNull bool) {
	value = strings.TrimSpace(raw)
	if value == "" {
		return "", true
	}
	switch value[0] {
	case '"':
		if end := findDoubleQuoteEnd(value); end > 0 {
			if unquoted, err := strconv.Unquote(value[:end+1]); err == nil {
				return unquoted, false
			}
			return value[1:end], false
		}
	case '\'':
		for index := 1; index < len(value); index++ {
			if value[index] != '\'' {
				continue
			}
			if index+1 < len(value) && value[index+1] == '\'' {
				index++
				continue
			}
			return strings.ReplaceAll(value[1:index], "''", "'"), false
		}
	}
	if index := strings.Index(value, " #"); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	if isYAMLNull(value) {
		return "", true
	}
	return value, false
}

func findDoubleQuoteEnd(value string) int {
	escaped := false
	for index := 1; index < len(value); index++ {
		char := value[index]
		if escaped {
			escaped = false
			continue
		}
		if char == '\\' {
			escaped = true
			continue
		}
		if char == '"' {
			return index
		}
	}
	return -1
}

func isYAMLNull(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "null", "~":
		return true
	default:
		return false
	}
}

func parseBoolValue(value string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "yes", "on", "1":
		return true
	case "false", "no", "off", "0":
		return false
	default:
		return fallback
	}
}

func splitModelList(value string) []string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "[")
	value = strings.TrimSuffix(value, "]")
	value = strings.NewReplacer(`"`, "", `'`, "").Replace(value)
	fields := strings.FieldsFunc(value, func(r rune) bool {
		switch r {
		case ',', '，', ';', '；', ' ', '\t', '\n', '\r':
			return true
		default:
			return false
		}
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func cleanExtraModels(prefix string, raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if prefix != "" && strings.HasPrefix(item, prefix+"/") {
			item = strings.TrimPrefix(item, prefix+"/")
		}
		if item == "" || strings.ContainsAny(item, " \t\r\n") {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// Credential returns the bearer credential and its source without logging it.
func (c Config) Credential() (string, string) {
	if c.APIKey != "" {
		return c.APIKey, "api_key"
	}
	if c.AccessToken != "" {
		return c.AccessToken, "access_token"
	}
	return "", "none"
}

// GatewayBase validates and returns the CloudBase gateway origin or custom base URL.
func (c Config) GatewayBase() (string, error) {
	if c.BaseURL != "" {
		return validateBaseURL(c.BaseURL, c.AllowCustomBaseURL)
	}
	if err := validateEnvID(c.EnvID); err != nil {
		return "", err
	}
	switch c.Region {
	case "", "cn":
		return "https://" + c.EnvID + ".api.tcloudbasegateway.com", nil
	case "intl":
		return "https://" + c.EnvID + ".api.intl.tcloudbasegateway.com", nil
	default:
		return "", fmt.Errorf("unsupported CloudBase region %q (use cn or intl)", c.Region)
	}
}

// CompletionEndpoint returns the Chat Completions endpoint for this config.
func (c Config) CompletionEndpoint() (string, error) {
	group := strings.Trim(strings.TrimSpace(c.ModelGroup), "/")
	if group == "" {
		group = defaultModelGroup
	}
	if !modelGroupPattern.MatchString(group) {
		return "", fmt.Errorf("model_group must be a single path segment")
	}
	base, err := c.GatewayBase()
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid CloudBase gateway URL")
	}
	path := strings.TrimRight(parsed.Path, "/")
	lowerPath := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lowerPath, "/chat/completions"):
		// The configured URL already points at the endpoint.
	case strings.Contains(lowerPath, "/v1/ai/"):
		index := strings.Index(lowerPath, "/v1/ai/")
		prefix := path[:index] + "/v1/ai/"
		rest := path[index+len("/v1/ai/"):]
		if slash := strings.Index(rest, "/"); slash >= 0 {
			path = prefix + group + rest[slash:]
		} else {
			path = prefix + group
		}
		if !strings.HasSuffix(strings.ToLower(path), "/chat/completions") {
			path += "/chat/completions"
		}
	default:
		path += "/v1/ai/" + group + "/chat/completions"
	}
	parsed.Path = path
	return parsed.String(), nil
}

// FunctionEndpoint returns the CloudBase function-v2 invocation endpoint.
func (c Config) FunctionEndpoint() (string, error) {
	name := strings.TrimSpace(c.FunctionName)
	if name == "" {
		return "", nil
	}
	if !functionNamePattern.MatchString(name) {
		return "", fmt.Errorf("function_name must match ^[A-Za-z][A-Za-z0-9_-]{0,58}[A-Za-z0-9]$")
	}
	base, err := c.GatewayBase()
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("invalid CloudBase gateway URL")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1/functions/" + url.PathEscape(name)
	return parsed.String(), nil
}

// StreamEndpoint validates and returns the HTTP streaming function endpoint.
func (c Config) StreamEndpoint() (string, error) {
	raw := strings.TrimSpace(c.StreamFunctionURL)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("invalid stream_function_url")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("stream_function_url must not contain credentials, query or fragment")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if !c.AllowCustomBaseURL {
		if scheme != "https" {
			return "", fmt.Errorf("stream_function_url must use https")
		}
		if parsed.Port() != "" && parsed.Port() != "443" {
			return "", fmt.Errorf("stream_function_url must not use a non-default port")
		}
		if !isOfficialStreamFunctionHost(host) {
			return "", fmt.Errorf("stream_function_url host is not an official CloudBase HTTP service domain")
		}
	} else if scheme != "https" && (scheme != "http" || !isLoopbackHost(host)) {
		return "", fmt.Errorf("stream_function_url must use https (http allowed only on loopback)")
	}
	return parsed.String(), nil
}

func isOfficialStreamFunctionHost(host string) bool {
	if isOfficialGatewayHost(host) {
		return true
	}
	for _, suffix := range []string{
		".app.tcloudbase.com",
		".tcloudbaseapp.com",
		".service.tcloudbase.com",
	} {
		if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
			return true
		}
	}
	return false
}

// Configured reports whether the plugin has enough settings to call upstream.
func (c Config) Configured() bool {
	if token, _ := c.Credential(); token == "" {
		return false
	}
	_, err := c.CompletionEndpoint()
	return err == nil
}

// OfficialUsageConfigured reports whether the optional read-only Tencent Cloud
// API credentials are enabled and complete enough for an on-demand query.
func (c Config) OfficialUsageConfigured() bool {
	return c.OfficialUsageEnabled && c.OfficialUsageSecretID != "" && c.OfficialUsageSecretKey != "" && c.EnvID != ""
}

func validateUsageRegion(region string) error {
	region = strings.ToLower(strings.TrimSpace(region))
	if !regionPattern.MatchString(region) {
		return fmt.Errorf("official_usage_region must be a Tencent Cloud region such as ap-shanghai")
	}
	return nil
}

func validateEnvID(envID string) error {
	if envID == "" {
		return fmt.Errorf("env_id is required")
	}
	if !envIDPattern.MatchString(envID) {
		return fmt.Errorf("env_id must be a single DNS label (letters, digits and hyphens only)")
	}
	return nil
}

func validateBaseURL(raw string, allowCustom bool) (string, error) {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return "", fmt.Errorf("invalid base_url")
	}
	if parsed.Host == "" || parsed.Hostname() == "" {
		return "", fmt.Errorf("base_url must include a host")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("base_url must not contain user credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("base_url must not contain a query or fragment")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if !allowCustom {
		if scheme != "https" {
			return "", fmt.Errorf("base_url must use https for official CloudBase gateways")
		}
		if parsed.Port() != "" && parsed.Port() != "443" {
			return "", fmt.Errorf("base_url must not use a non-default port")
		}
		if !isOfficialGatewayHost(host) {
			return "", fmt.Errorf("base_url host is not an official CloudBase gateway; set allow_custom_base_url=true for a custom endpoint")
		}
	} else if scheme != "https" {
		if scheme != "http" || !isLoopbackHost(host) {
			return "", fmt.Errorf("base_url must use https (http is allowed only for loopback tests)")
		}
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func isOfficialGatewayHost(host string) bool {
	for _, suffix := range []string{
		".api.tcloudbasegateway.com",
		".api.tcloudbasegateway.cn",
		".api.tcloudbasegateway.com.cn",
		".api.intl.tcloudbasegateway.com",
	} {
		if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
			return true
		}
	}
	return false
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
