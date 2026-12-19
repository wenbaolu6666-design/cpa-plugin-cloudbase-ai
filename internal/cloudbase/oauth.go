package cloudbase

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

const (
	oauthClientID           = "cloudbase-toolbox"
	oauthEndpointCN         = "https://tcb-api.cloud.tencent.com/qcloud-tcb/v1/oauth"
	oauthEndpointINTL       = "https://tcb-api.tencentcloud.com/qcloud-tcb/v1/oauth"
	oauthRefreshEndpointURL = "https://iaas.cloud.tencent.com/tcb_refresh"
	oauthAuthBaseCN         = "https://tcb.cloud.tencent.com/dev#/cli-auth"
	oauthAuthBaseINTL       = "https://tcb.tencentcloud.com/dev#/cli-auth"
	oauthRefreshSkew        = 2 * time.Minute
	oauthRefreshCacheTTL    = 2 * time.Hour
	oauthPollTimeout        = 25 * time.Second
	oauthRequestTimeout     = 20 * time.Second
	maxOAuthResponseBytes   = 1 << 20
)

var errOAuthReauthRequired = errors.New("CloudBase authorization has expired; sign in again")

type oauthLoginSession struct {
	state           string
	provider        string
	site            string
	deviceCode      string
	userCode        string
	verificationURL string
	callbackPort    int
	deviceHash      string
	interval        time.Duration
	expiresAt       time.Time
	nextPollAt      time.Time
	polling         bool
	result          *pluginapi.AuthLoginPollResponse
	server          *http.Server
	done            chan struct{}
	closeOnce       sync.Once
}

type oauthCredential struct {
	Type               string `json:"type"`
	Provider           string `json:"provider"`
	AuthKind           string `json:"auth_kind"`
	Region             string `json:"region"`
	SecretID           string `json:"secret_id"`
	SecretKey          string `json:"secret_key"`
	Token              string `json:"token"`
	AccessTokenExpired int64  `json:"access_token_expired"`
	Expired            int64  `json:"expired"`
	AuthTime           int64  `json:"auth_time,omitempty"`
	RefreshToken       string `json:"refresh_token"`
	UIN                string `json:"uin,omitempty"`
	Hash               string `json:"hash,omitempty"`
	AuthSource         string `json:"auth_source,omitempty"`
	EnvID              string `json:"env_id,omitempty"`
	EnvName            string `json:"env_name,omitempty"`
	EnvRegion          string `json:"env_region,omitempty"`
	Label              string `json:"label,omitempty"`
}

type oauthRefreshFlight struct {
	done chan struct{}
	cred oauthCredential
	err  error
}

type recentOAuthRefresh struct {
	cred      oauthCredential
	createdAt time.Time
}

type oauthEnvInfo struct {
	EnvID   string
	Alias   string
	Region  string
	EnvType string
	Status  string
}

type oauthDeviceInfo struct {
	MAC  string `json:"mac"`
	OS   string `json:"os"`
	Hash string `json:"hash"`
}

func oauthSystemInfo() string {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown"
	}
	platform := runtime.GOOS
	switch platform {
	case "windows":
		platform = "Windows"
	case "darwin":
		platform = "macOS"
	case "linux":
		platform = "Linux"
	}
	return hostname + "/" + platform
}

func normalizeOAuthSite(region string) string {
	if strings.EqualFold(strings.TrimSpace(region), "intl") {
		return "intl"
	}
	return "cn"
}

func oauthSite(cfg Config) string {
	return normalizeOAuthSite(cfg.Region)
}

func (p *Plugin) oauthAPIEndpoint(site string) string {
	if value := strings.TrimRight(strings.TrimSpace(p.oauthEndpoint), "/"); value != "" {
		return value
	}
	if normalizeOAuthSite(site) == "intl" {
		return oauthEndpointINTL
	}
	return oauthEndpointCN
}

func (p *Plugin) oauthRefreshAPI() string {
	if value := strings.TrimSpace(p.oauthRefreshEndpoint); value != "" {
		return value
	}
	return oauthRefreshEndpointURL
}

func (p *Plugin) oauthAuthBase(site string) string {
	if value := strings.TrimSpace(p.oauthAuthBaseOverride); value != "" {
		return value
	}
	if normalizeOAuthSite(site) == "intl" {
		return oauthAuthBaseINTL
	}
	return oauthAuthBaseCN
}

func (p *Plugin) oauthEnvAPIEndpoint() string {
	if value := strings.TrimSpace(p.envAPIEndpoint); value != "" {
		return value
	}
	return tcbAPIEndpoint
}

func buildOAuthVerificationURL(base, userCode string) string {
	base = strings.TrimSpace(base)
	query := url.Values{}
	query.Set("user_code", strings.TrimSpace(userCode))
	query.Set("from", "cli")
	query.Set("flow", "device")
	encoded := query.Encode()
	if index := strings.Index(base, "#"); index >= 0 {
		fragment := base[index+1:]
		separator := "?"
		if strings.Contains(fragment, "?") {
			separator = "&"
		}
		return base[:index+1] + fragment + separator + encoded
	}
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	return base + separator + encoded
}

func oauthRandomState() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func oauthDeviceIdentity() oauthDeviceInfo {
	mac := "00:00:00:00:00:00"
	if interfaces, err := net.Interfaces(); err == nil {
		for _, iface := range interfaces {
			if iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
				continue
			}
			value := strings.ToLower(iface.HardwareAddr.String())
			if value != "" && value != "00:00:00:00:00:00" {
				mac = value
				break
			}
		}
	}
	sum := md5.Sum([]byte(mac))
	return oauthDeviceInfo{MAC: mac, OS: oauthSystemInfo(), Hash: hex.EncodeToString(sum[:])}
}

func (p *Plugin) postOAuthJSON(ctx context.Context, endpoint string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "cpa-plugin-cloudbase-ai/"+Version)
	response, err := p.client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxOAuthResponseBytes+1))
	if err != nil {
		return response.StatusCode, nil, err
	}
	if len(body) > maxOAuthResponseBytes {
		return response.StatusCode, nil, fmt.Errorf("CloudBase OAuth response is too large")
	}
	return response.StatusCode, body, nil
}

func decodeOAuthJSONMap(raw []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func oauthEnvelopeResult(body []byte) (map[string]any, string, error) {
	envelope, err := decodeOAuthJSONMap(body)
	if err != nil {
		return nil, "", err
	}
	code := oauthString(mapValue(envelope, "code"))
	if code != "" && !strings.EqualFold(code, "NORMAL") {
		return nil, code, fmt.Errorf("CloudBase OAuth returned code %s", code)
	}
	result, ok := mapValue(envelope, "result")
	if !ok {
		return nil, code, fmt.Errorf("CloudBase OAuth response has no result")
	}
	if nested, ok := result.(map[string]any); ok {
		return nested, code, nil
	}
	return nil, code, fmt.Errorf("CloudBase OAuth result is not an object")
}

func (p *Plugin) startDeviceOAuthLogin(raw []byte) (pluginapi.AuthLoginStartResponse, error) {
	var req pluginapi.AuthLoginStartRequest
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase login request", http.StatusBadRequest)
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" && !strings.EqualFold(provider, ProviderID) {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("invalid_entry", "unknown CloudBase OAuth provider: "+provider, http.StatusBadRequest)
	}
	site := oauthSite(p.Config())
	ctx, cancel := context.WithTimeout(p.ctx, oauthRequestTimeout)
	defer cancel()
	status, body, err := p.postOAuthJSON(ctx, p.oauthAPIEndpoint(site)+"/device/code", map[string]any{"client_id": oauthClientID})
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_unavailable", "无法连接腾讯云开发登录服务: "+err.Error(), http.StatusBadGateway)
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_unavailable", fmt.Sprintf("腾讯云开发登录服务暂时不可用 (HTTP %d)", status), http.StatusBadGateway)
	}
	result, _, err := oauthEnvelopeResult(body)
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_invalid_response", "腾讯云开发登录返回无效: "+err.Error(), http.StatusBadGateway)
	}
	deviceCode := oauthString(mapValue(result, "deviceCode", "device_code"))
	userCode := oauthString(mapValue(result, "userCode", "user_code"))
	expiresIn := oauthInt64(mapValue(result, "expiresIn", "expires_in"))
	intervalSeconds := oauthInt64(mapValue(result, "interval"))
	if deviceCode == "" || userCode == "" {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_invalid_response", "腾讯云开发登录未返回设备码或用户码", http.StatusBadGateway)
	}
	if expiresIn <= 0 {
		expiresIn = 600
	}
	if intervalSeconds <= 0 {
		intervalSeconds = 5
	}
	state, err := oauthRandomState()
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_state_failed", "无法生成登录状态", http.StatusInternalServerError)
	}
	now := p.now()
	verificationURL := buildOAuthVerificationURL(p.oauthAuthBase(site), userCode)
	session := &oauthLoginSession{
		state: state, provider: ProviderID, site: site, deviceCode: deviceCode, userCode: userCode,
		verificationURL: verificationURL, interval: time.Duration(intervalSeconds) * time.Second,
		expiresAt: now.Add(time.Duration(expiresIn) * time.Second),
		done:      make(chan struct{}),
	}
	p.oauthMu.Lock()
	if p.oauthLogins == nil {
		p.oauthLogins = make(map[string]*oauthLoginSession)
	}
	for key, item := range p.oauthLogins {
		if item == nil || now.After(item.expiresAt) {
			delete(p.oauthLogins, key)
		}
	}
	if len(p.oauthLogins) >= 16 {
		var oldestKey string
		var oldest time.Time
		for key, item := range p.oauthLogins {
			if item != nil && (oldestKey == "" || item.expiresAt.Before(oldest)) {
				oldestKey, oldest = key, item.expiresAt
			}
		}
		delete(p.oauthLogins, oldestKey)
	}
	p.oauthLogins[state] = session
	p.oauthMu.Unlock()
	return pluginapi.AuthLoginStartResponse{
		Provider: ProviderID, URL: verificationURL, State: state, ExpiresAt: session.expiresAt.UTC(),
		Metadata: map[string]any{
			"flow": "device", "user_code": userCode, "device_code": deviceCode,
			"expires_in": expiresIn, "interval": intervalSeconds, "verification": verificationURL,
		},
	}, nil
}

func (p *Plugin) startOAuthLogin(raw []byte) (pluginapi.AuthLoginStartResponse, error) {
	var req pluginapi.AuthLoginStartRequest
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase login request", http.StatusBadRequest)
	}
	provider := strings.TrimSpace(req.Provider)
	if provider != "" && !strings.EqualFold(provider, ProviderID) {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("invalid_entry", "unknown CloudBase OAuth provider: "+provider, http.StatusBadRequest)
	}
	site := oauthSite(p.Config())
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_callback_unavailable", "无法启动 CloudBase 本机授权回调: "+err.Error(), http.StatusConflict)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	device := oauthDeviceIdentity()
	state, err := oauthRandomState()
	if err != nil {
		_ = listener.Close()
		return pluginapi.AuthLoginStartResponse{}, pluginabi.NewError("oauth_state_failed", "无法生成登录状态", http.StatusInternalServerError)
	}
	session := &oauthLoginSession{
		state: state, provider: ProviderID, site: site, expiresAt: p.now().Add(10 * time.Minute),
		callbackPort: port, deviceHash: device.Hash, done: make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handleOAuthCallback)
	session.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	p.oauthMu.Lock()
	if p.oauthLogins == nil {
		p.oauthLogins = make(map[string]*oauthLoginSession)
	}
	for key, old := range p.oauthLogins {
		if old == nil || p.now().After(old.expiresAt) {
			delete(p.oauthLogins, key)
		}
	}
	p.oauthLogins[state] = session
	p.oauthMu.Unlock()
	go func() {
		if serveErr := session.server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			p.failOAuthWebLogin(session, "CloudBase 本机授权回调服务异常")
		}
	}()
	go func() {
		timer := time.NewTimer(10 * time.Minute)
		defer timer.Stop()
		select {
		case <-session.done:
		case <-p.ctx.Done():
			p.failOAuthWebLogin(session, "插件已关闭，CloudBase 授权已取消")
		case <-timer.C:
			p.failOAuthWebLogin(session, "CloudBase 授权超时，请重新开始")
		}
	}()
	callbackURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	params := url.Values{}
	params.Set("port", fmt.Sprintf("%d", port))
	params.Set("hash", device.Hash)
	params.Set("mac", device.MAC)
	params.Set("os", device.OS)
	params.Set("from", "cli")
	params.Set("allowNoEnv", "true")
	authHost := "tcb.cloud.tencent.com"
	if site == "intl" {
		authHost = "tcb.tencentcloud.com"
	}
	redirectURL := "https://" + authHost + "/dev#/cli-auth?" + params.Encode()
	outer := url.Values{}
	outer.Set("cliAuth", "1")
	outer.Set("_redirect_uri", redirectURL)
	outer.Set("authCallbackUrl", callbackURL)
	for key, values := range params {
		outer[key] = append([]string(nil), values...)
	}
	loginURL := "https://" + authHost + "/login?" + outer.Encode()
	session.verificationURL = loginURL
	return pluginapi.AuthLoginStartResponse{
		Provider: ProviderID, URL: loginURL, State: state, ExpiresAt: session.expiresAt.UTC(),
		Metadata: map[string]any{"flow": "web", "expires_in": 600},
	}, nil
}

func (p *Plugin) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "*")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	query := r.URL.Query()
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err == nil {
			for key := range r.PostForm {
				query.Set(key, r.PostForm.Get(key))
			}
		}
	}
	port, _ := strconv.Atoi(strings.TrimSpace(query.Get("port")))
	hash := strings.TrimSpace(query.Get("hash"))
	var session *oauthLoginSession
	p.oauthMu.Lock()
	var fallback *oauthLoginSession
	for _, candidate := range p.oauthLogins {
		if candidate != nil && candidate.callbackPort == port && candidate.callbackPort > 0 && candidate.server != nil {
			if hash == "" || candidate.deviceHash == "" || strings.EqualFold(hash, candidate.deviceHash) {
				session = candidate
			} else {
				fallback = candidate
			}
		}
	}
	if session == nil && fallback != nil {
		http.Error(w, "CloudBase 登录回调校验失败，请返回 ECPA 重新授权。", http.StatusBadRequest)
		p.oauthMu.Unlock()
		return
	}
	if session == nil && port == 0 {
		for _, candidate := range p.oauthLogins {
			if candidate != nil && candidate.server != nil && candidate.result == nil {
				if fallback != nil {
					fallback = nil
					break
				}
				fallback = candidate
			}
		}
		if fallback != nil {
			session = fallback
		}
	}
	p.oauthMu.Unlock()
	if session == nil {
		http.Error(w, "CloudBase 登录回调无效或已过期，请返回 ECPA 重新授权。", http.StatusNotFound)
		return
	}
	oauthErr := strings.TrimSpace(query.Get("error"))
	if oauthErr == "" {
		oauthErr = strings.TrimSpace(query.Get("error_description"))
	}
	if oauthErr != "" {
		p.failOAuthWebLogin(session, "CloudBase 授权被拒绝: "+oauthErr)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<!doctype html><meta charset='utf-8'><h3>CloudBase 授权失败，请返回 ECPA 重试。</h3>"))
		return
	}
	values := make(map[string]any, len(query))
	for key := range query {
		values[key] = query.Get(key)
	}
	if strings.TrimSpace(query.Get("html")) != "" {
		p.oauthMu.Lock()
		completed := session.result != nil
		p.oauthMu.Unlock()
		if completed {
			_, _ = w.Write([]byte("<!doctype html><meta charset='utf-8'><h3>CloudBase 授权已收到，可以关闭此窗口并返回 ECPA。</h3>"))
			return
		}
	}
	cred, err := credentialFromOAuthMap(values, session.site, p.now())
	if err != nil {
		p.failOAuthWebLogin(session, "CloudBase 授权未返回有效临时凭证: "+err.Error())
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<!doctype html><meta charset='utf-8'><h3>CloudBase 授权失败，请返回 ECPA 重试。</h3>"))
		return
	}
	auths, err := p.buildOAuthAuths(cred, p.Config())
	if err != nil {
		p.failOAuthWebLogin(session, redactOAuthMessage(err.Error(), cred))
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<!doctype html><meta charset='utf-8'><h3>CloudBase 授权失败</h3><p>" + html.EscapeString(redactOAuthMessage(err.Error(), cred)) + "</p>"))
		return
	}
	result := pluginapi.AuthLoginPollResponse{
		Status: pluginapi.AuthLoginStatusSuccess, Message: "CloudBase 授权成功", Auth: auths[0], Auths: auths,
	}
	if len(auths) > 1 {
		result.Message = fmt.Sprintf("CloudBase 授权成功，已接入 %d 个云开发环境", len(auths))
	}
	p.oauthMu.Lock()
	if current := p.oauthLogins[session.state]; current != nil {
		copy := result
		current.result = &copy
	}
	p.oauthMu.Unlock()
	_, _ = w.Write([]byte("<!doctype html><meta charset='utf-8'><h3>CloudBase 授权已收到，可以关闭此窗口并返回 ECPA。</h3>"))
	go func() {
		time.Sleep(200 * time.Millisecond)
		p.closeOAuthLoginSession(session)
	}()
}

func (p *Plugin) failOAuthWebLogin(session *oauthLoginSession, message string) {
	if session == nil {
		return
	}
	p.oauthMu.Lock()
	if current := p.oauthLogins[session.state]; current != nil {
		copy := oauthLoginStatusError(message)
		current.result = &copy
	}
	p.oauthMu.Unlock()
	go func() {
		time.Sleep(200 * time.Millisecond)
		p.closeOAuthLoginSession(session)
	}()
}

func (p *Plugin) closeOAuthLoginSession(session *oauthLoginSession) {
	if session == nil {
		return
	}
	session.closeOnce.Do(func() {
		close(session.done)
		if session.server != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = session.server.Shutdown(ctx)
			if ctx.Err() != nil {
				_ = session.server.Close()
			}
		}
	})
}

func (p *Plugin) closeOAuthLogins() {
	p.oauthMu.Lock()
	sessions := make([]*oauthLoginSession, 0, len(p.oauthLogins))
	for _, session := range p.oauthLogins {
		if session != nil {
			sessions = append(sessions, session)
		}
	}
	p.oauthMu.Unlock()
	for _, session := range sessions {
		p.closeOAuthLoginSession(session)
	}
}

func (p *Plugin) pollOAuthLogin(raw []byte) (pluginapi.AuthLoginPollResponse, error) {
	var req pluginapi.AuthLoginPollRequest
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return pluginapi.AuthLoginPollResponse{}, pluginabi.NewError("invalid_request", "invalid CloudBase login poll request", http.StatusBadRequest)
	}
	state := strings.TrimSpace(req.State)
	if state == "" {
		return oauthLoginStatusError("登录状态缺失，请重新开始"), nil
	}
	now := p.now()
	p.oauthMu.Lock()
	session := p.oauthLogins[state]
	if session == nil {
		p.oauthMu.Unlock()
		return oauthLoginStatusError("CloudBase 登录会话不存在或已过期，请重新开始"), nil
	}
	if session.result != nil {
		result := *session.result
		p.oauthMu.Unlock()
		return result, nil
	}
	if now.After(session.expiresAt) {
		result := oauthLoginStatusError("CloudBase 登录超时，请重新开始")
		session.result = &result
		p.oauthMu.Unlock()
		return result, nil
	}
	if session.polling || now.Before(session.nextPollAt) {
		p.oauthMu.Unlock()
		return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "等待浏览器完成腾讯云开发授权…"}, nil
	}
	if strings.TrimSpace(session.deviceCode) == "" {
		p.oauthMu.Unlock()
		return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "等待浏览器完成腾讯云开发授权…"}, nil
	}
	session.polling = true
	deviceCode := session.deviceCode
	site := session.site
	interval := session.interval
	p.oauthMu.Unlock()

	cred, pollStatus, pollErr := p.pollOAuthToken(deviceCode, site)
	nextDelay := interval
	var result pluginapi.AuthLoginPollResponse
	if pollErr != nil {
		result = oauthLoginStatusError(redactOAuthMessage(pollErr.Error(), cred))
	} else if pollStatus == "pending" {
		result = pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "等待浏览器完成腾讯云开发授权…"}
	} else if pollStatus == "slow_down" {
		nextDelay += 5 * time.Second
		result = pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusPending, Message: "腾讯云开发要求降低登录轮询频率…"}
	} else if pollStatus == "reauth" {
		result = oauthLoginStatusError("腾讯云开发登录授权已失效，请重新开始")
	} else {
		auths, err := p.buildOAuthAuths(cred, p.Config())
		if err != nil {
			result = oauthLoginStatusError(redactOAuthMessage(err.Error(), cred))
		} else {
			message := "CloudBase 授权成功"
			if len(auths) > 1 {
				message = fmt.Sprintf("CloudBase 授权成功，已接入 %d 个云开发环境", len(auths))
			}
			result = pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusSuccess, Message: message, Auth: auths[0], Auths: auths}
		}
	}
	p.oauthMu.Lock()
	if current := p.oauthLogins[state]; current != nil {
		current.polling = false
		current.nextPollAt = p.now().Add(nextDelay)
		if result.Status != pluginapi.AuthLoginStatusPending {
			copy := result
			current.result = &copy
		}
	}
	p.oauthMu.Unlock()
	if result.Status != pluginapi.AuthLoginStatusPending {
		p.closeOAuthLoginSession(session)
	}
	return result, nil
}

func oauthLoginStatusError(message string) pluginapi.AuthLoginPollResponse {
	return pluginapi.AuthLoginPollResponse{Status: pluginapi.AuthLoginStatusError, Message: message}
}

func (p *Plugin) pollOAuthToken(deviceCode, site string) (oauthCredential, string, error) {
	ctx, cancel := context.WithTimeout(p.ctx, oauthPollTimeout)
	defer cancel()
	payload := map[string]any{
		"device_code": deviceCode,
		"client_id":   oauthClientID,
		"grant_type":  "urn:ietf:params:oauth:grant-type:device_code",
		"device_info": oauthDeviceIdentity(),
	}
	status, body, err := p.postOAuthJSON(ctx, p.oauthAPIEndpoint(site)+"/token", payload)
	if err != nil {
		return oauthCredential{}, "", fmt.Errorf("CloudBase OAuth token request failed: %w", err)
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return oauthCredential{}, "", fmt.Errorf("CloudBase OAuth service returned HTTP %d", status)
	}
	result, _, err := oauthEnvelopeResult(body)
	if err != nil {
		return oauthCredential{}, "", err
	}
	if oauthErr := oauthString(mapValue(result, "error")); oauthErr != "" {
		description := oauthString(mapValue(result, "errorDescription", "error_description"))
		switch strings.ToLower(oauthErr) {
		case "authorization_pending":
			return oauthCredential{}, "pending", nil
		case "slow_down":
			return oauthCredential{}, "slow_down", nil
		case "expired_token":
			return oauthCredential{}, "reauth", errors.New("设备码已过期，请重新开始授权")
		case "access_denied":
			return oauthCredential{}, "reauth", errors.New("用户拒绝了 CloudBase 授权")
		default:
			if description != "" {
				oauthErr += ": " + description
			}
			return oauthCredential{}, "reauth", errors.New(oauthErr)
		}
	}
	cred, err := credentialFromOAuthMap(result, site, p.now())
	if err != nil {
		return oauthCredential{}, "", err
	}
	return cred, "success", nil
}
