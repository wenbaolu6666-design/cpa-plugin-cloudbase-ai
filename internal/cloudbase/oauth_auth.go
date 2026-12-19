package cloudbase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func (p *Plugin) buildOAuthAuths(cred oauthCredential, cfg Config) ([]pluginapi.AuthData, error) {
	cred.Region = normalizeOAuthSite(cred.Region)
	var envs []oauthEnvInfo
	switch {
	case strings.TrimSpace(cfg.EnvID) != "":
		if err := validateEnvID(cfg.EnvID); err != nil {
			return nil, fmt.Errorf("配置中的 env_id 无效: %w", err)
		}
		region := strings.TrimSpace(cfg.OfficialUsageRegion)
		if region == "" {
			region = defaultUsageRegion
		}
		envs = []oauthEnvInfo{{EnvID: strings.TrimSpace(cfg.EnvID), Region: region}}
	case strings.TrimSpace(cred.EnvID) != "":
		if err := validateEnvID(cred.EnvID); err != nil {
			return nil, fmt.Errorf("OAuth 返回的 env_id 无效: %w", err)
		}
		region := strings.TrimSpace(cred.EnvRegion)
		if region == "" {
			region = defaultUsageRegion
		}
		envs = []oauthEnvInfo{{EnvID: strings.TrimSpace(cred.EnvID), Alias: cred.EnvName, Region: region}}
	default:
		ctx, cancel := context.WithTimeout(p.ctx, 25*time.Second)
		discovered, err := p.discoverOAuthEnvironments(ctx, cred)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("CloudBase 授权成功，但读取云开发环境列表失败: %w（可在插件配置填写 env_id 后重试登录）", err)
		}
		if len(discovered) == 0 {
			return nil, fmt.Errorf("CloudBase 授权成功，但账号下没有可用的云开发环境；请先在控制台创建环境，或在插件配置填写 env_id 后重试登录")
		}
		envs = discovered
	}
	auths := make([]pluginapi.AuthData, 0, len(envs))
	seen := make(map[string]struct{}, len(envs))
	for _, env := range envs {
		envID := strings.TrimSpace(env.EnvID)
		if envID == "" {
			continue
		}
		if _, exists := seen[envID]; exists {
			continue
		}
		seen[envID] = struct{}{}
		current := cred
		current.EnvID = envID
		current.EnvName = strings.TrimSpace(env.Alias)
		current.EnvRegion = strings.TrimSpace(env.Region)
		if current.EnvRegion == "" {
			current.EnvRegion = defaultUsageRegion
		}
		if strings.TrimSpace(current.Label) == "" {
			current.Label = oauthLabel(current)
		}
		auths = append(auths, p.oauthAuthData(current, nil, nil, "", ""))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("CloudBase 授权结果中没有有效的 env_id")
	}
	sort.Slice(auths, func(i, j int) bool { return auths[i].ID < auths[j].ID })
	return auths, nil
}

func (p *Plugin) discoverOAuthEnvironments(ctx context.Context, cred oauthCredential) ([]oauthEnvInfo, error) {
	regions := []string{"ap-shanghai", "ap-guangzhou", "ap-singapore"}
	if normalizeOAuthSite(cred.Region) == "intl" {
		regions = []string{"ap-singapore"}
	}
	var (
		envs     []oauthEnvInfo
		firstErr error
	)
	seen := make(map[string]struct{})
	for _, region := range regions {
		items, err := p.describeEnvsInRegion(ctx, cred, region)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, item := range items {
			envID := strings.TrimSpace(item.EnvID)
			if envID == "" {
				continue
			}
			if _, ok := seen[envID]; ok {
				continue
			}
			seen[envID] = struct{}{}
			if strings.TrimSpace(item.Region) == "" {
				item.Region = region
			}
			envs = append(envs, item)
		}
	}
	sort.Slice(envs, func(i, j int) bool { return envs[i].EnvID < envs[j].EnvID })
	if len(envs) > 0 {
		return envs, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, nil
}

func (p *Plugin) describeEnvsInRegion(ctx context.Context, cred oauthCredential, region string) ([]oauthEnvInfo, error) {
	payload := []byte(`{"Limit":100,"Offset":0}`)
	request, err := newTC3Request(ctx, p.oauthEnvAPIEndpoint(), cred.SecretID, cred.SecretKey, region, "DescribeEnvs", payload, p.now())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cred.Token) != "" {
		request.Header.Set("X-TC-Token", cred.Token)
	}
	response, err := p.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("DescribeEnvs 请求失败: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxOAuthResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 DescribeEnvs 响应失败: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := redactOAuthMessage(strings.TrimSpace(string(body)), cred)
		return nil, fmt.Errorf("DescribeEnvs HTTP %d: %s", response.StatusCode, truncateText(message, 240))
	}
	var envelope struct {
		Response struct {
			EnvList []struct {
				EnvID   string `json:"EnvId"`
				Alias   string `json:"Alias"`
				Region  string `json:"Region"`
				EnvType string `json:"EnvType"`
				Status  string `json:"Status"`
			} `json:"EnvList"`
			Error     *tencentError `json:"Error"`
			RequestID string        `json:"RequestId"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("DescribeEnvs 响应无法解析")
	}
	if envelope.Response.Error != nil {
		message := redactOAuthMessage(envelope.Response.Error.Message, cred)
		if message == "" {
			message = envelope.Response.Error.Code
		}
		return nil, fmt.Errorf("DescribeEnvs %s: %s", envelope.Response.Error.Code, message)
	}
	items := make([]oauthEnvInfo, 0, len(envelope.Response.EnvList))
	for _, item := range envelope.Response.EnvList {
		envID := strings.TrimSpace(item.EnvID)
		if err := validateEnvID(envID); err != nil {
			continue
		}
		items = append(items, oauthEnvInfo{
			EnvID: envID, Alias: strings.TrimSpace(item.Alias), Region: strings.TrimSpace(item.Region),
			EnvType: strings.TrimSpace(item.EnvType), Status: strings.TrimSpace(item.Status),
		})
	}
	return items, nil
}

func (p *Plugin) oauthAuthData(c oauthCredential, reqMeta map[string]any, reqAttrs map[string]string, fallbackID, fallbackFile string) pluginapi.AuthData {
	c.Type, c.Provider, c.AuthKind = ProviderID, ProviderID, "oauth"
	c.Region = normalizeOAuthSite(c.Region)
	id := strings.TrimSpace(fallbackID)
	if id == "" {
		id = oauthAuthID(c)
	}
	fileName := strings.TrimSpace(fallbackFile)
	if fileName == "" {
		if path := strings.TrimSpace(attrValue(reqAttrs, "path")); path != "" {
			fileName = authFileName(path)
		}
	}
	if fileName == "" {
		fileName = id + ".json"
	}
	raw, err := json.Marshal(c)
	if err != nil {
		raw = []byte("{}")
	}
	label := oauthLabel(c)
	meta := sanitizeOAuthMetadata(reqMeta)
	meta["type"] = ProviderID
	meta["provider"] = ProviderID
	meta["oauth_provider"] = ProviderID
	meta["auth_kind"] = "oauth"
	meta["account_id"] = id
	meta["env_id"] = c.EnvID
	meta["env_name"] = c.EnvName
	meta["env_region"] = c.EnvRegion
	meta["region"] = c.Region
	meta["label"] = label
	if c.UIN != "" {
		meta["uin"] = c.UIN
	}
	attrs := make(map[string]string, len(reqAttrs)+3)
	for key, value := range reqAttrs {
		if strings.TrimSpace(value) != "" {
			attrs[key] = value
		}
	}
	attrs["oauth_provider"] = ProviderID
	attrs["env_id"] = c.EnvID
	attrs["region"] = c.Region
	return pluginapi.AuthData{
		Provider: ProviderID, ID: id, FileName: fileName, Label: label, StorageJSON: raw,
		Metadata: meta, Attributes: attrs, NextRefreshAfter: c.refreshAt(),
	}
}

func sanitizeOAuthMetadata(input map[string]any) map[string]any {
	out := make(map[string]any, len(input)+8)
	for key, value := range input {
		if isOAuthSecretKey(key) {
			continue
		}
		out[key] = value
	}
	return out
}

func isOAuthSecretKey(key string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(key), "_", ""), "-", ""))
	switch normalized {
	case "secretid", "secretkey", "tmpsecretid", "tmpsecretkey", "token", "tmptoken", "sessiontoken",
		"accesstoken", "refreshtoken", "apikey", "tmpexpired", "secret", "password":
		return true
	}
	return strings.Contains(normalized, "secret") || strings.Contains(normalized, "token") || strings.Contains(normalized, "apikey")
}

func attrValue(attrs map[string]string, key string) string {
	if attrs == nil {
		return ""
	}
	return attrs[key]
}

func (p *Plugin) parseOAuthAuth(raw []byte) (pluginapi.AuthParseResponse, error) {
	var req pluginapi.AuthParseRequest
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return pluginapi.AuthParseResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase auth parse request", http.StatusBadRequest)
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" && !strings.EqualFold(provider, ProviderID) {
		return pluginapi.AuthParseResponse{}, nil
	}
	cred, err := parseOAuthCredential(req.RawJSON)
	if err != nil {
		return pluginapi.AuthParseResponse{}, nil
	}
	cfg := p.Config()
	if strings.TrimSpace(cred.EnvID) == "" {
		cred.EnvID = strings.TrimSpace(cfg.EnvID)
	}
	if strings.TrimSpace(cred.EnvRegion) == "" {
		cred.EnvRegion = strings.TrimSpace(cfg.OfficialUsageRegion)
	}
	if strings.TrimSpace(cred.Region) == "" {
		cred.Region = oauthSite(cfg)
	}
	if err := cred.validate(); err != nil {
		return pluginapi.AuthParseResponse{}, nil
	}
	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" && strings.TrimSpace(req.Path) != "" {
		fileName = authFileName(req.Path)
	}
	auth := p.oauthAuthData(cred, nil, nil, "", fileName)
	auth.StorageJSON = append([]byte(nil), req.RawJSON...)
	return pluginapi.AuthParseResponse{Handled: true, Auth: auth}, nil
}

func (p *Plugin) refreshOAuthAuth(raw []byte) (pluginapi.AuthRefreshResponse, error) {
	var req pluginapi.AuthRefreshRequest
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase refresh request", http.StatusBadRequest)
	}
	if provider := strings.TrimSpace(req.AuthProvider); provider != "" && !strings.EqualFold(provider, ProviderID) {
		return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("unauthorized", "CloudBase credential is required", http.StatusUnauthorized)
	}
	current, err := parseOAuthCredential(req.StorageJSON)
	if err != nil {
		return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("unauthorized", "CloudBase credential is invalid; sign in again", http.StatusUnauthorized)
	}
	if strings.TrimSpace(current.EnvID) == "" {
		current.EnvID = strings.TrimSpace(p.Config().EnvID)
	}
	if err := current.validate(); err != nil {
		return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("unauthorized", "CloudBase credential is incomplete; sign in again", http.StatusUnauthorized)
	}
	ctx, cancel := context.WithTimeout(p.ctx, oauthRequestTimeout)
	next, err := p.refreshOAuthCredential(ctx, strings.TrimSpace(req.AuthID), current)
	cancel()
	if err != nil {
		if errors.Is(err, errOAuthReauthRequired) {
			return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("reauth_required", "CloudBase 登录已失效，请重新授权: "+redactOAuthMessage(err.Error(), current), http.StatusUnauthorized)
		}
		return pluginapi.AuthRefreshResponse{}, pluginabi.NewError("refresh_failed", "CloudBase 令牌刷新失败: "+redactOAuthMessage(err.Error(), current), http.StatusBadGateway)
	}
	next.EnvID = current.EnvID
	next.EnvName = current.EnvName
	next.EnvRegion = current.EnvRegion
	if strings.TrimSpace(next.Label) == "" {
		next.Label = current.Label
	}
	auth := p.oauthAuthData(next, req.Metadata, req.Attributes, strings.TrimSpace(req.AuthID), "")
	return pluginapi.AuthRefreshResponse{Auth: auth, NextRefreshAfter: auth.NextRefreshAfter}, nil
}

func (p *Plugin) modelsForOAuth(raw []byte) (pluginapi.ModelResponse, error) {
	var req pluginapi.AuthModelRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return pluginapi.ModelResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase model request: "+err.Error(), http.StatusBadRequest)
		}
	}
	cfg := p.Config()
	rules := exclusionRules(req.Host)
	p.setExcludedRules(rules)
	cred, err := parseOAuthCredential(req.StorageJSON)
	if err != nil {
		return pluginapi.ModelResponse{Provider: ProviderID, Models: []pluginapi.ModelInfo{}}, nil
	}
	if strings.TrimSpace(cred.EnvID) == "" {
		cred.EnvID = strings.TrimSpace(cfg.EnvID)
	}
	if strings.TrimSpace(cred.EnvID) == "" {
		return pluginapi.ModelResponse{Provider: ProviderID, Models: []pluginapi.ModelInfo{}}, nil
	}
	return pluginapi.ModelResponse{Provider: ProviderID, Models: staticModelsFor(cfg, rules)}, nil
}

func (p *Plugin) oauthAccounts() []panelOAuthAccount {
	p.hostMu.RLock()
	hostCall := p.hostCall
	p.hostMu.RUnlock()
	if hostCall == nil {
		return nil
	}
	raw, err := hostCall(pluginabi.MethodHostAuthList, []byte(`{}`))
	if err != nil {
		return nil
	}
	var envelope struct {
		OK     bool             `json:"ok"`
		Result json.RawMessage  `json:"result"`
		Error  *pluginabi.Error `json:"error,omitempty"`
	}
	if json.Unmarshal(raw, &envelope) != nil || !envelope.OK {
		return nil
	}
	var response pluginapi.HostAuthListResponse
	if json.Unmarshal(envelope.Result, &response) != nil {
		return nil
	}
	accounts := make([]panelOAuthAccount, 0, len(response.Files))
	for _, file := range response.Files {
		provider := file.Provider
		if provider == "" {
			provider = file.Type
		}
		if !strings.EqualFold(strings.TrimSpace(provider), ProviderID) {
			continue
		}
		accounts = append(accounts, panelOAuthAccount{
			ID: file.ID, Name: file.Name, Label: file.Label, Status: file.Status,
			Disabled: file.Disabled, Unavailable: file.Unavailable,
		})
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].ID < accounts[j].ID })
	return accounts
}

func (p *Plugin) resolveExecutionConfig(req pluginapi.ExecutorRequest, cfg Config) (Config, *oauthCredential, error) {
	if len(strings.TrimSpace(string(req.StorageJSON))) == 0 {
		return cfg, nil, nil
	}
	provider := strings.TrimSpace(req.AuthProvider)
	if provider != "" && !strings.EqualFold(provider, ProviderID) {
		return cfg, nil, pluginabi.NewError("unauthorized", "CloudBase OAuth account is required", http.StatusUnauthorized)
	}
	cred, err := parseOAuthCredential(req.StorageJSON)
	if err != nil {
		if cfg.Configured() {
			return cfg, nil, nil
		}
		return cfg, nil, pluginabi.NewError("unauthorized", "CloudBase OAuth 凭据无效，请重新授权", http.StatusUnauthorized)
	}
	if strings.TrimSpace(cred.EnvID) == "" {
		cred.EnvID = strings.TrimSpace(cfg.EnvID)
	}
	if err := cred.validate(); err != nil {
		return cfg, nil, pluginabi.NewError("unauthorized", "CloudBase OAuth 凭据不完整，请重新授权", http.StatusUnauthorized)
	}
	if cred.needsRefresh(p.now()) {
		ctx, cancel := context.WithTimeout(p.ctx, oauthRequestTimeout)
		next, refreshErr := p.refreshOAuthCredential(ctx, strings.TrimSpace(req.AuthID), cred)
		cancel()
		if refreshErr != nil {
			if errors.Is(refreshErr, errOAuthReauthRequired) {
				return cfg, nil, pluginabi.NewError("reauth_required", "CloudBase 登录已失效，请重新授权", http.StatusUnauthorized)
			}
			return cfg, nil, pluginabi.NewError("refresh_failed", "CloudBase 访问令牌刷新失败，请稍后重试", http.StatusBadGateway)
		}
		cred = next
		p.persistRefreshedOAuthCredential(req, cred)
	}
	cfg.EnvID = cred.EnvID
	cfg.Region = cred.Region
	cfg.runtimeSecrets = append([]string(nil), cred.SecretID, cred.SecretKey, cred.Token, cred.RefreshToken)
	return cfg, &cred, nil
}

func (p *Plugin) persistRefreshedOAuthCredential(req pluginapi.ExecutorRequest, cred oauthCredential) {
	p.hostMu.RLock()
	hostCall := p.hostCall
	p.hostMu.RUnlock()
	if hostCall == nil {
		return
	}
	name := ""
	if path := strings.TrimSpace(attrValue(req.AuthAttributes, "path")); path != "" {
		name = authFileName(path)
	}
	if name == "" {
		authID := strings.TrimSpace(req.AuthID)
		if authID == "" {
			authID = oauthAuthID(cred)
		}
		name = authID + ".json"
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return
	}
	metadata := sanitizeOAuthMetadata(req.AuthMetadata)
	if len(metadata) > 0 {
		merged, decodeErr := decodeOAuthJSONMap(raw)
		if decodeErr == nil {
			reserved := credentialMap(cred)
			for key, value := range metadata {
				if _, exists := mapValue(reserved, key); !exists {
					merged[key] = value
				}
			}
			raw, _ = json.Marshal(merged)
		}
	}
	_ = p.callHost(pluginabi.MethodHostAuthSave, map[string]any{"name": name, "json": json.RawMessage(raw)})
}

func credentialMap(cred oauthCredential) map[string]any {
	return map[string]any{
		"type": cred.Type, "provider": cred.Provider, "auth_kind": cred.AuthKind, "region": cred.Region,
		"secret_id": cred.SecretID, "secret_key": cred.SecretKey, "token": cred.Token,
		"access_token_expired": cred.AccessTokenExpired, "expired": cred.Expired, "auth_time": cred.AuthTime,
		"refresh_token": cred.RefreshToken, "uin": cred.UIN, "hash": cred.Hash, "auth_source": cred.AuthSource,
		"env_id": cred.EnvID, "env_name": cred.EnvName, "env_region": cred.EnvRegion, "label": cred.Label,
	}
}

func authFileName(path string) string {
	return filepath.Base(strings.ReplaceAll(strings.TrimSpace(path), `\`, "/"))
}
