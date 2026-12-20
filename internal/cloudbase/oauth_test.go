package cloudbase

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func oauthTestCredential(now time.Time) oauthCredential {
	return oauthCredential{
		Type:               ProviderID,
		Provider:           ProviderID,
		AuthKind:           "oauth",
		Region:             "cn",
		SecretID:           "AKIDoauthTest",
		SecretKey:          "secret-key-oauth-test",
		Token:              "session-token-oauth-test",
		AccessTokenExpired: now.Add(time.Hour).UnixMilli(),
		Expired:            now.Add(30 * 24 * time.Hour).UnixMilli(),
		AuthTime:           now.UnixMilli(),
		RefreshToken:       "refresh-token-oauth-test",
		UIN:                "100000000001",
		Hash:               "0123456789abcdef0123456789abcdef",
		EnvID:              "prod-oauth-test",
		EnvName:            "测试环境",
		EnvRegion:          "ap-shanghai",
	}
}

func TestBuildOAuthVerificationURL(t *testing.T) {
	got := buildOAuthVerificationURL("https://tcb.cloud.tencent.com/dev#/cli-auth", "ABCD-1234")
	if got != "https://tcb.cloud.tencent.com/dev#/cli-auth?flow=device&from=cli&user_code=ABCD-1234" {
		t.Fatalf("verification URL = %q", got)
	}
	intl := buildOAuthVerificationURL("https://tcb.tencentcloud.com/dev#/cli-auth", "WXYZ-5678")
	if !strings.HasPrefix(intl, "https://tcb.tencentcloud.com/dev#/cli-auth?") || !strings.Contains(intl, "user_code=WXYZ-5678") {
		t.Fatalf("intl verification URL = %q", intl)
	}
}

func TestOAuthLoginStartUsesDeviceFlow(t *testing.T) {
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/device/code" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"code":"NORMAL","result":{"device_code":"device-abc","user_code":"ABCD-1234","verification_uri":"https://tcb.cloud.tencent.com/dev#/cli-auth","expires_in":600,"interval":3}}`))
	}))
	defer server.Close()

	p := NewPlugin(nil)
	p.oauthEndpoint = server.URL + "/oauth"
	p.oauthAuthBaseOverride = "https://tcb.cloud.tencent.com/dev#/cli-auth"
	raw, _ := json.Marshal(pluginapi.AuthLoginStartRequest{Provider: ProviderID})
	result, err := p.startDeviceOAuthLogin(raw)
	if err != nil {
		t.Fatalf("start login: %v", err)
	}
	response := result
	if payload["client_id"] != oauthClientID {
		t.Fatalf("client_id = %#v, want %q", payload["client_id"], oauthClientID)
	}
	if response.Provider != ProviderID || response.State == "" {
		t.Fatalf("start response = %#v", response)
	}
	if !strings.HasPrefix(response.URL, "https://tcb.cloud.tencent.com/dev#/cli-auth?") ||
		!strings.Contains(response.URL, "user_code=ABCD-1234") ||
		!strings.Contains(response.URL, "flow=device") {
		t.Fatalf("verification URL = %q", response.URL)
	}
	if response.Metadata["flow"] != "device" || response.Metadata["user_code"] != "ABCD-1234" {
		t.Fatalf("start metadata = %#v", response.Metadata)
	}
	if !response.ExpiresAt.After(time.Now()) {
		t.Fatalf("expiresAt = %v", response.ExpiresAt)
	}
}

func TestOAuthLoginPollPendingThenSuccessAndDiscoversEnvironment(t *testing.T) {
	var (
		mu         sync.Mutex
		tokenCalls int
		envCalls   int
		envAuth    string
		envToken   string
		envAction  string
		tokenBody  map[string]any
		now        = time.Now()
		expiresAt  = now.Add(time.Hour).UnixMilli()
		refreshExp = now.Add(30 * 24 * time.Hour).UnixMilli()
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/oauth/device/code":
			_, _ = w.Write([]byte(`{"code":"NORMAL","result":{"device_code":"device-success","user_code":"SUCC-1234","expires_in":600,"interval":1}}`))
		case "/oauth/token":
			mu.Lock()
			tokenCalls++
			call := tokenCalls
			_ = json.Unmarshal(body, &tokenBody)
			mu.Unlock()
			if call == 1 {
				_, _ = w.Write([]byte(`{"code":"NORMAL","result":{"error":"authorization_pending"}}`))
				return
			}
			response := map[string]any{
				"code": "NORMAL",
				"result": map[string]any{
					"secretId": "AKIDlogin", "secretKey": "secret-login", "token": "session-login",
					"accessTokenExpired": expiresAt, "expired": refreshExp, "refreshToken": "refresh-login", "uin": "123456789",
				},
			}
			_ = json.NewEncoder(w).Encode(response)
		case "/tcb":
			mu.Lock()
			envCalls++
			envAuth = r.Header.Get("Authorization")
			envToken = r.Header.Get("X-TC-Token")
			envAction = r.Header.Get("X-TC-Action")
			mu.Unlock()
			if r.Header.Get("X-TC-Region") == "ap-shanghai" {
				_, _ = w.Write([]byte(`{"Response":{"EnvList":[{"EnvId":"prod-oauth-env","Alias":"测试云开发","Region":"ap-shanghai","Status":"NORMAL"}],"RequestId":"req-1"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"Response":{"EnvList":[],"RequestId":"req-2"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	p := NewPlugin(nil)
	p.oauthEndpoint = server.URL + "/oauth"
	p.oauthAuthBaseOverride = "https://tcb.cloud.tencent.com/dev#/cli-auth"
	p.envAPIEndpoint = server.URL + "/tcb"
	startRaw, _ := json.Marshal(pluginapi.AuthLoginStartRequest{Provider: ProviderID})
	startResult, err := p.startDeviceOAuthLogin(startRaw)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	start := startResult
	pollRaw, _ := json.Marshal(pluginapi.AuthLoginPollRequest{Provider: ProviderID, State: start.State})

	pendingResult, err := p.HandleMethod(pluginabi.MethodAuthLoginPoll, pollRaw)
	if err != nil {
		t.Fatalf("poll pending: %v", err)
	}
	if pending := pendingResult.(pluginapi.AuthLoginPollResponse); pending.Status != pluginapi.AuthLoginStatusPending {
		t.Fatalf("first poll = %#v, want pending", pending)
	}
	p.oauthMu.Lock()
	p.oauthLogins[start.State].nextPollAt = time.Time{}
	p.oauthMu.Unlock()

	successResult, err := p.HandleMethod(pluginabi.MethodAuthLoginPoll, pollRaw)
	if err != nil {
		t.Fatalf("poll success: %v", err)
	}
	success := successResult.(pluginapi.AuthLoginPollResponse)
	if success.Status != pluginapi.AuthLoginStatusSuccess || len(success.Auths) != 1 {
		t.Fatalf("second poll = %#v", success)
	}
	auth := success.Auths[0]
	if auth.Provider != ProviderID || auth.ID == "" || auth.FileName == "" || len(auth.StorageJSON) == 0 {
		t.Fatalf("auth data = %#v", auth)
	}
	if auth.Metadata["env_id"] != "prod-oauth-env" || auth.Metadata["oauth_provider"] != ProviderID {
		t.Fatalf("auth metadata = %#v", auth.Metadata)
	}
	if auth.Label != "CloudBase · 测试云开发 (prod-oauth-env)" {
		t.Fatalf("auth label = %q", auth.Label)
	}
	cred, err := parseOAuthCredential(auth.StorageJSON)
	if err != nil || cred.EnvID != "prod-oauth-env" || cred.SecretID != "AKIDlogin" {
		t.Fatalf("stored credential = %#v, err=%v", cred, err)
	}
	for key, value := range auth.Metadata {
		secret := "secret-login"
		if text, ok := value.(string); ok && strings.Contains(text, secret) {
			t.Fatalf("metadata %s leaked secret", key)
		}
	}
	if !auth.NextRefreshAfter.Before(time.UnixMilli(expiresAt)) {
		t.Fatalf("NextRefreshAfter = %v, expected before %v", auth.NextRefreshAfter, time.UnixMilli(expiresAt))
	}
	mu.Lock()
	defer mu.Unlock()
	if tokenCalls != 2 || envCalls != 3 || envToken != "session-login" || envAction != "DescribeEnvs" {
		t.Fatalf("tokenCalls=%d envCalls=%d envToken=%q envAction=%q", tokenCalls, envCalls, envToken, envAction)
	}
	if !strings.Contains(envAuth, "TC3-HMAC-SHA256 Credential=AKIDlogin/") {
		t.Fatalf("DescribeEnvs Authorization = %q", envAuth)
	}
	if tokenBody["client_id"] != oauthClientID || tokenBody["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code" {
		t.Fatalf("token poll body = %#v", tokenBody)
	}
}

func TestOAuthLoginPollAccessDenied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/device/code":
			_, _ = w.Write([]byte(`{"code":"NORMAL","result":{"device_code":"device-denied","user_code":"DENY-1234","expires_in":600,"interval":1}}`))
		case "/oauth/token":
			_, _ = w.Write([]byte(`{"code":"NORMAL","result":{"error":"access_denied","error_description":"denied by user"}}`))
		}
	}))
	defer server.Close()
	p := NewPlugin(nil)
	p.oauthEndpoint = server.URL + "/oauth"
	startResult, err := p.startDeviceOAuthLogin([]byte(`{"Provider":"cloudbase-ai"}`))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	start := startResult
	raw, _ := json.Marshal(pluginapi.AuthLoginPollRequest{State: start.State})
	pollResult, err := p.HandleMethod(pluginabi.MethodAuthLoginPoll, raw)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if poll := pollResult.(pluginapi.AuthLoginPollResponse); poll.Status != pluginapi.AuthLoginStatusError {
		t.Fatalf("poll = %#v, want error", poll)
	}
}

func TestOAuthParseAndRefreshRoundTrip(t *testing.T) {
	now := time.Now()
	cred := oauthTestCredential(now)
	credJSON, _ := json.Marshal(cred)
	var refreshBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/refresh" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &refreshBody)
		_, _ = w.Write([]byte(`{"code":0,"data":{"secretId":"AKIDrefreshed","secretKey":"secret-refreshed","token":"session-refreshed","accessTokenExpired":` + jsonNumber64(now.Add(2*time.Hour).UnixMilli()) + `,"expired":` + jsonNumber64(now.Add(60*24*time.Hour).UnixMilli()) + `,"refreshToken":"refresh-refreshed"}}`))
	}))
	defer server.Close()
	p := NewPlugin(nil)
	p.oauthRefreshEndpoint = server.URL + "/refresh"

	parseRaw, _ := json.Marshal(pluginapi.AuthParseRequest{Provider: ProviderID, FileName: "cloudbase-custom.json", RawJSON: credJSON})
	parseResult, err := p.HandleMethod(pluginabi.MethodAuthParse, parseRaw)
	if err != nil {
		t.Fatalf("parse auth: %v", err)
	}
	parsed := parseResult.(pluginapi.AuthParseResponse)
	if !parsed.Handled || parsed.Auth.Provider != ProviderID || parsed.Auth.FileName != "cloudbase-custom.json" {
		t.Fatalf("parsed auth = %#v", parsed)
	}
	authID := parsed.Auth.ID
	refreshRaw, _ := json.Marshal(pluginapi.AuthRefreshRequest{
		AuthID: authID, AuthProvider: ProviderID, StorageJSON: credJSON,
		Metadata: map[string]any{"note": "keep-me"}, Attributes: map[string]string{"custom": "yes"},
	})
	refreshResult, err := p.HandleMethod(pluginabi.MethodAuthRefresh, refreshRaw)
	if err != nil {
		t.Fatalf("refresh auth: %v", err)
	}
	refreshed := refreshResult.(pluginapi.AuthRefreshResponse)
	if refreshed.Auth.ID != authID || refreshed.Auth.Metadata["note"] != "keep-me" || refreshed.Auth.Attributes["custom"] != "yes" {
		t.Fatalf("refreshed auth = %#v", refreshed.Auth)
	}
	next, err := parseOAuthCredential(refreshed.Auth.StorageJSON)
	if err != nil {
		t.Fatalf("parse refreshed credential: %v", err)
	}
	if next.SecretID != "AKIDrefreshed" || next.Token != "session-refreshed" || next.RefreshToken != "refresh-refreshed" {
		t.Fatalf("refreshed credential = %#v", next)
	}
	if next.EnvID != cred.EnvID || next.EnvName != cred.EnvName || next.EnvRegion != cred.EnvRegion {
		t.Fatalf("refresh lost environment: %#v", next)
	}
	if refreshBody["tmpSecretId"] != cred.SecretID || refreshBody["refreshToken"] != cred.RefreshToken || refreshBody["envId"] != cred.EnvID {
		t.Fatalf("refresh body = %#v", refreshBody)
	}
	if !refreshed.NextRefreshAfter.After(now) {
		t.Fatalf("NextRefreshAfter = %v", refreshed.NextRefreshAfter)
	}
}

func TestModelsForOAuthRequiresValidCredential(t *testing.T) {
	p := NewPlugin(nil)
	credJSON, _ := json.Marshal(oauthTestCredential(time.Now()))
	raw, _ := json.Marshal(pluginapi.AuthModelRequest{AuthID: "auth-1", AuthProvider: ProviderID, StorageJSON: credJSON})
	result, err := p.HandleMethod(pluginabi.MethodModelForAuth, raw)
	if err != nil {
		t.Fatalf("models for auth: %v", err)
	}
	models := result.(pluginapi.ModelResponse)
	if models.Provider != ProviderID || len(models.Models) != 4 || models.Models[0].ID != "cloudbase/hy4-flash" {
		t.Fatalf("models = %#v", models)
	}
	empty, err := p.HandleMethod(pluginabi.MethodModelForAuth, []byte(`{}`))
	if err != nil {
		t.Fatalf("empty models: %v", err)
	}
	if len(empty.(pluginapi.ModelResponse).Models) != 0 {
		t.Fatalf("unexpected models without credential: %#v", empty)
	}
}

func jsonNumber64(value int64) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestGatewayTC3SigningMatchesOfficialCLI(t *testing.T) {
	cred := oauthCredential{SecretID: "AKIDtest123", SecretKey: "secretKeyTest456", Token: "sessionToken789"}
	body := []byte(`{"model":"hy4-flash","stream":false}`)
	now := time.Unix(1765771200, 0).UTC()
	request, err := newCloudBaseGatewayTC3Request(context.Background(), "https://prod-abc.api.tcloudbasegateway.com/v1/ai/cloudbase/chat/completions", cred, body, now)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	const want = "TC3-HMAC-SHA256 Credential=AKIDtest123/2025-12-15/tcb/tc3_request, SignedHeaders=content-type;host;x-tc-action, Signature=50d7deb1691c0460979846f04685b043c47ba696e4117263d885119ee4288814, Timestamp=1765771200, Token=sessionToken789"
	if got := request.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization = %q\nwant %q", got, want)
	}
}

func TestOAuthWebCallbackCompletesLogin(t *testing.T) {
	var envCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		envCalls++
		_, _ = w.Write([]byte(`{"Response":{"EnvList":[{"EnvId":"prod-web-callback","Alias":"Web 环境","Region":"ap-shanghai"}],"RequestId":"req-web"}}`))
	}))
	defer server.Close()
	p := NewPlugin(nil)
	p.envAPIEndpoint = server.URL
	startResult, err := p.HandleMethod(pluginabi.MethodAuthLoginStart, []byte(`{"Provider":"cloudbase-ai"}`))
	if err != nil {
		t.Fatalf("start web login: %v", err)
	}
	start := startResult.(pluginapi.AuthLoginStartResponse)
	parsed, err := url.Parse(start.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Host != "tcb.cloud.tencent.com" || parsed.Path != "/login" {
		t.Fatalf("login URL = %q", start.URL)
	}
	query := parsed.Query()
	if query.Get("cliAuth") != "1" || query.Get("allowNoEnv") != "true" || query.Get("hash") == "" {
		t.Fatalf("login query = %#v", query)
	}
	callback, _ := url.Parse(query.Get("authCallbackUrl"))
	if callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" {
		t.Fatalf("callback URL = %q", callback.String())
	}
	port := callback.Port()
	p.oauthMu.Lock()
	session := p.oauthLogins[start.State]
	p.oauthMu.Unlock()
	if session == nil {
		t.Fatal("web login session missing")
	}
	response, err := http.Get("http://" + callback.Host + "/?" + url.Values{
		"port": {port}, "hash": {session.deviceHash}, "secretId": {"AKIDweb"}, "secretKey": {"secret-web"},
		"token": {"token-web"}, "accessTokenExpired": {jsonNumber64(time.Now().Add(time.Hour).UnixMilli())},
		"expired": {jsonNumber64(time.Now().Add(30 * 24 * time.Hour).UnixMilli())}, "refreshToken": {"refresh-web"},
	}.Encode())
	if err != nil {
		t.Fatalf("callback request: %v", err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "授权已收到") {
		t.Fatalf("callback response = %d %s", response.StatusCode, body)
	}
	pollRaw, _ := json.Marshal(pluginapi.AuthLoginPollRequest{State: start.State})
	pollResult, err := p.HandleMethod(pluginabi.MethodAuthLoginPoll, pollRaw)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	poll := pollResult.(pluginapi.AuthLoginPollResponse)
	if poll.Status != pluginapi.AuthLoginStatusSuccess || len(poll.Auths) != 1 || poll.Auths[0].Metadata["env_id"] != "prod-web-callback" {
		t.Fatalf("poll = %#v", poll)
	}
	if envCalls != 3 {
		t.Fatalf("env discovery calls = %d, want 3", envCalls)
	}
}

func TestOAuthExecuteUsesSignedGatewayRequest(t *testing.T) {
	now := time.Now()
	cred := oauthTestCredential(now)
	credJSON, _ := json.Marshal(cred)
	var (
		gotAuth string
		gotBody []byte
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ai/cloudbase/chat/completions" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-oauth","model":"hy4-flash","choices":[{"index":0,"message":{"role":"assistant","content":"oauth-pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.AllowCustomBaseURL = true
	cfg.FunctionName = ""
	p := configuredPlugin(t, cfg, nil)
	payload := []byte(`{"model":"cloudbase/hy4-flash","messages":[{"role":"user","content":"ping"}]}`)
	raw, _ := json.Marshal(executionRequest{ExecutorRequest: pluginapi.ExecutorRequest{
		AuthID: "auth-oauth", AuthProvider: ProviderID, Model: "cloudbase/hy4-flash",
		Payload: payload, StorageJSON: credJSON,
	}})
	result, err := p.HandleMethod(pluginabi.MethodExecutorExecute, raw)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	response := result.(pluginapi.ExecutorResponse)
	if !strings.Contains(string(response.Payload), "oauth-pong") {
		t.Fatalf("response = %s", response.Payload)
	}
	if !strings.HasPrefix(gotAuth, "TC3-HMAC-SHA256 Credential=AKIDoauthTest/") ||
		!strings.Contains(gotAuth, "Token=session-token-oauth-test") ||
		!strings.Contains(gotAuth, ", Timestamp=") {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	var sent map[string]any
	if json.Unmarshal(gotBody, &sent) != nil || sent["model"] != "hy4-flash" || sent["stream"] != false {
		t.Fatalf("request body = %s", gotBody)
	}
	if usage := p.stats.snapshot(); usage.TotalTokens != 5 || usage.Successes != 1 {
		t.Fatalf("stats = %#v", usage)
	}
}

func TestOAuthExecuteRefreshesExpiredTokenAndSavesIt(t *testing.T) {
	now := time.Now()
	cred := oauthTestCredential(now)
	cred.AccessTokenExpired = now.Add(-time.Hour).UnixMilli()
	credJSON, _ := json.Marshal(cred)
	var (
		mu           sync.Mutex
		refreshCalls int
		gatewayCalls int
		saveName     string
		gatewayAuth  string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/refresh":
			mu.Lock()
			refreshCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"data":{"secretId":"AKIDrefreshed","secretKey":"secret-refreshed","token":"session-refreshed","accessTokenExpired":` + jsonNumber64(now.Add(2*time.Hour).UnixMilli()) + `,"expired":` + jsonNumber64(now.Add(60*24*time.Hour).UnixMilli()) + `,"refreshToken":"refresh-refreshed"}}`))
		case "/v1/ai/cloudbase/chat/completions":
			mu.Lock()
			gatewayCalls++
			gatewayAuth = r.Header.Get("Authorization")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmpl-refresh","model":"hy4-flash","choices":[{"index":0,"message":{"role":"assistant","content":"refreshed-pong"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg := DefaultConfig()
	cfg.BaseURL = server.URL
	cfg.AllowCustomBaseURL = true
	cfg.FunctionName = ""
	p := configuredPlugin(t, cfg, func(method string, payload []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthSave {
			var body struct {
				Name string          `json:"name"`
				JSON json.RawMessage `json:"json"`
			}
			_ = json.Unmarshal(payload, &body)
			mu.Lock()
			saveName = body.Name
			mu.Unlock()
		}
		return []byte(`{"ok":true}`), nil
	})
	p.oauthRefreshEndpoint = server.URL + "/refresh"
	payload := []byte(`{"model":"cloudbase/hy4-flash","messages":[{"role":"user","content":"ping"}]}`)
	raw, _ := json.Marshal(executionRequest{ExecutorRequest: pluginapi.ExecutorRequest{
		AuthID: "auth-refresh", AuthProvider: ProviderID, Model: "cloudbase/hy4-flash", Payload: payload, StorageJSON: credJSON,
		AuthAttributes: map[string]string{"path": `C:\auth\cloudbase-saved.json`},
	}})
	if _, err := p.HandleMethod(pluginabi.MethodExecutorExecute, raw); err != nil {
		t.Fatalf("execute: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if refreshCalls != 1 || gatewayCalls != 1 {
		t.Fatalf("refreshCalls=%d gatewayCalls=%d", refreshCalls, gatewayCalls)
	}
	if !strings.Contains(gatewayAuth, "Credential=AKIDrefreshed/") || !strings.Contains(gatewayAuth, "Token=session-refreshed") {
		t.Fatalf("gateway Authorization = %q", gatewayAuth)
	}
	if saveName != "cloudbase-saved.json" {
		t.Fatalf("host auth save name = %q", saveName)
	}
}
