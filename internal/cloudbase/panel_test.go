package cloudbase

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func fixedNow(t *testing.T, p *Plugin, date string) {
	t.Helper()
	parsed, err := time.ParseInLocation("2006-01-02 15:04:05", date+" 12:00:00", time.Local)
	if err != nil {
		t.Fatalf("parse fixed time: %v", err)
	}
	p.nowFn = func() time.Time { return parsed }
}

func managementCall(t *testing.T, p *Plugin, method, path string) pluginapi.ManagementResponse {
	t.Helper()
	raw, err := json.Marshal(pluginapi.ManagementRequest{Method: method, Path: path})
	if err != nil {
		t.Fatalf("marshal management request: %v", err)
	}
	result, err := p.HandleMethod(pluginabi.MethodManagementHandle, raw)
	if err != nil {
		t.Fatalf("management call: %v", err)
	}
	response, ok := result.(pluginapi.ManagementResponse)
	if !ok {
		t.Fatalf("management response type = %T", result)
	}
	return response
}

func TestManagementRegistration(t *testing.T) {
	p := NewPlugin(nil)
	result, err := p.HandleMethod(pluginabi.MethodManagementRegister, nil)
	if err != nil {
		t.Fatalf("management register: %v", err)
	}
	reg, ok := result.(pluginapi.ManagementRegistrationResponse)
	if !ok {
		t.Fatalf("registration type = %T", result)
	}
	if len(reg.Routes) != 2 ||
		reg.Routes[0].Method != http.MethodGet || reg.Routes[0].Path != "/v0/management/cloudbase-ai/api/state" ||
		reg.Routes[1].Method != http.MethodPost || reg.Routes[1].Path != "/v0/management/cloudbase-ai/api/official-usage" {
		t.Fatalf("routes = %#v", reg.Routes)
	}
	if len(reg.Resources) != 1 || reg.Resources[0].Path != "/panel" || reg.Resources[0].Menu != "云开发 AI 资源包" {
		t.Fatalf("resources = %#v", reg.Resources)
	}
}

func TestPanelStateOnLaunchDate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-panel123"
	cfg.APIKey = "panel-secret-key-123"
	p := configuredPlugin(t, cfg, nil)
	fixedNow(t, p, "2026-12-15")
	p.stats.recordSuccess("cloudbase/hy4-flash", 10, 20, 30, p.now())
	p.stats.recordFailure("cloudbase/hy4", "model disabled", p.now())

	response := managementCall(t, p, http.MethodGet, "/v0/management/cloudbase-ai/api/state")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if strings.Contains(string(response.Body), "panel-secret-key-123") {
		t.Fatal("panel state leaked the CloudBase API key")
	}
	var state panelState
	if err := json.Unmarshal(response.Body, &state); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if !state.Config.Configured || !state.Config.HasAPIKey || state.Config.HasAccessToken || state.Config.CredentialSource != "api_key" {
		t.Fatalf("config state = %#v", state.Config)
	}
	if state.Config.Gateway != "https://prod-panel123.api.tcloudbasegateway.com" {
		t.Fatalf("gateway = %q", state.Config.Gateway)
	}
	if len(state.Models) != 4 || state.Models[0].ID != "cloudbase/hy4-flash" || !state.Models[0].InGrowthPack {
		t.Fatalf("models = %#v", state.Models)
	}
	if len(state.Phases) != 2 || state.Phases[0].Current || !state.Phases[1].Current {
		t.Fatalf("phases current flags = %#v", state.Phases)
	}
	if state.Pack.CurrentPhase != "二期" || state.Pack.TokenQuota != "10 亿" || state.Pack.ImageQuota != "10 万张" {
		t.Fatalf("pack = %#v", state.Pack)
	}
	if state.Pack.DaysToPhaseEnd != 17 {
		t.Fatalf("days to phase end = %d, want 17", state.Pack.DaysToPhaseEnd)
	}
	if state.Governance.Active || state.Governance.DaysUntil != 6 || state.Governance.EffectiveDate != "2026-12-21" {
		t.Fatalf("governance = %#v", state.Governance)
	}
	if len(state.Governance.Allowed) != 3 || !strings.Contains(state.Governance.Denied, "第三方 HTTP") {
		t.Fatalf("governance sources = %#v", state.Governance)
	}
	if state.Usage.Requests != 2 || state.Usage.Successes != 1 || state.Usage.Failures != 1 || state.Usage.TotalTokens != 30 {
		t.Fatalf("usage = %#v", state.Usage)
	}
	if len(state.Usage.Models) != 2 || state.Usage.LastError != "model disabled" {
		t.Fatalf("usage models = %#v", state.Usage)
	}
	if state.Links["governance"] != "https://docs.cloudbase.net/ai/ai-inspire-plan-usage-governance" {
		t.Fatalf("links = %#v", state.Links)
	}
}

func TestGovernanceActiveOnEffectiveDate(t *testing.T) {
	p := NewPlugin(nil)
	fixedNow(t, p, "2026-12-21")
	state := p.buildPanelState()
	if !state.Governance.Active || state.Governance.DaysUntil != 0 {
		t.Fatalf("governance = %#v", state.Governance)
	}
	if state.Governance.EffectiveDate != "2026-12-21" {
		t.Fatalf("effective date = %q", state.Governance.EffectiveDate)
	}
}

func TestPanelStateOutsideAnnouncementWindow(t *testing.T) {
	p := NewPlugin(nil)
	fixedNow(t, p, "2027-01-02")
	state := p.buildPanelState()
	if state.Pack.CurrentPhase != "非公告活动期" || state.Pack.TokenQuota != "以账号为准" {
		t.Fatalf("pack = %#v", state.Pack)
	}
	for _, phase := range state.Phases {
		if phase.Current {
			t.Fatalf("phase should not be current: %#v", phase)
		}
	}
}

func TestPanelStateUnconfigured(t *testing.T) {
	p := NewPlugin(nil)
	state := p.buildPanelState()
	if state.Config.Configured || state.Config.HasAPIKey || state.Config.CredentialSource != "none" || state.Config.Error == "" {
		t.Fatalf("config state = %#v", state.Config)
	}
}

func TestPanelResourceAndErrors(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-panel123"
	cfg.APIKey = "panel-secret-key-123"
	p := configuredPlugin(t, cfg, nil)
	response := managementCall(t, p, http.MethodGet, "/v0/resource/plugins/cloudbase-ai/panel")
	if response.StatusCode != http.StatusOK || response.Headers.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("panel response = %d %q", response.StatusCode, response.Headers.Get("Content-Type"))
	}
	if response.Headers.Get("Content-Security-Policy") == "" {
		t.Fatal("panel response is missing a Content-Security-Policy header")
	}
	html := string(response.Body)
	for _, expected := range []string{"云开发 AI 资源包", "来源治理提醒", "modelsBody", "管理密钥", "v0/management/cloudbase-ai/api/state"} {
		if !strings.Contains(html, expected) {
			t.Fatalf("panel HTML missing %q", expected)
		}
	}
	if strings.Contains(html, "panel-secret-key-123") {
		t.Fatal("panel HTML must never contain configured credentials")
	}
	if strings.Contains(html, "<script src=") || strings.Contains(html, "<link rel=\"stylesheet\" href=\"http") {
		t.Fatal("panel must not load remote scripts or stylesheets")
	}

	if got := managementCall(t, p, http.MethodPost, "/v0/management/cloudbase-ai/api/state").StatusCode; got != http.StatusMethodNotAllowed {
		t.Fatalf("POST state status = %d, want 405", got)
	}
	if got := managementCall(t, p, http.MethodGet, "/v0/management/cloudbase-ai/unknown").StatusCode; got != http.StatusNotFound {
		t.Fatalf("unknown route status = %d, want 404", got)
	}
	if got := managementCall(t, p, http.MethodGet, "/v0/resource/plugins/cloudbase-ai/api/state").StatusCode; got != http.StatusNotFound {
		t.Fatalf("resource-prefixed state route status = %d, want 404", got)
	}
}

func TestPanelHTMLHasNoRemoteDependencies(t *testing.T) {
	html := string(panelHTML)
	if strings.Contains(html, "http://") && !strings.Contains(html, "http://127.0.0.1") {
		t.Fatal("unexpected http:// reference in panel HTML")
	}
	for _, id := range []string{"modelsBody", "phasesBody", "usageBody", "configGrid", "govSummary", "keyBar"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("panel missing element id %q", id)
		}
	}
}

func TestGovernanceUsesShanghaiCalendarDate(t *testing.T) {
	p := NewPlugin(nil)
	p.nowFn = func() time.Time {
		return time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC)
	}
	state := p.buildPanelState()
	if !state.Governance.Active || state.Governance.DaysUntil != 0 {
		t.Fatalf("Shanghai Dec 21 01:00 should activate governance: %#v", state.Governance)
	}
	if state.Phases[1].Current != true {
		t.Fatalf("current phase flags = %#v", state.Phases)
	}
}

func TestDaysUntilInclusiveExpired(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, shanghaiLocation)
	if got := daysUntilInclusive(now, "2026-12-31"); got != 0 {
		t.Fatalf("daysUntilInclusive after expiry = %d, want 0", got)
	}
	if got := daysUntilInclusive(now, "2027-01-02"); got != 1 {
		t.Fatalf("daysUntilInclusive on end date = %d, want 1", got)
	}
}

func TestManagementRegistrationUsesHostBasePath(t *testing.T) {
	p := NewPlugin(nil)
	raw, _ := json.Marshal(pluginapi.ManagementRegistrationRequest{
		BasePath:         "/v8/management",
		ResourceBasePath: "/v8/resource/plugins/custom-cloudbase",
	})
	result, err := p.HandleMethod(pluginabi.MethodManagementRegister, raw)
	if err != nil {
		t.Fatalf("management register: %v", err)
	}
	reg := result.(pluginapi.ManagementRegistrationResponse)
	if len(reg.Routes) != 2 || reg.Routes[0].Path != "/v8/management/cloudbase-ai/api/state" ||
		reg.Routes[1].Path != "/v8/management/cloudbase-ai/api/official-usage" {
		t.Fatalf("routes = %#v", reg.Routes)
	}
	oldPath := managementCall(t, p, http.MethodGet, "/v0/management/cloudbase-ai/api/state")
	if oldPath.StatusCode != http.StatusNotFound {
		t.Fatalf("old management base path status = %d, want 404", oldPath.StatusCode)
	}
	panel := managementCall(t, p, http.MethodGet, "/v8/resource/plugins/custom-cloudbase/panel")
	if panel.StatusCode != http.StatusOK {
		t.Fatalf("custom resource panel status = %d, want 200", panel.StatusCode)
	}
	if !strings.Contains(string(panel.Body), "/v8/management/cloudbase-ai/api/state") {
		t.Fatal("panel HTML did not receive the host-selected management state path")
	}
	if !strings.Contains(string(panel.Body), "/v8/management/cloudbase-ai/api/official-usage") {
		t.Fatal("panel HTML did not receive the host-selected official usage path")
	}
}

func TestPanelStateOfficialUsageDoesNotExposeSecrets(t *testing.T) {
	cfg := DefaultConfig()
	cfg.EnvID = "prod-panel123"
	cfg.APIKey = "panel-secret-key-123"
	cfg.OfficialUsageEnabled = true
	cfg.OfficialUsageSecretID = "AKIDpanel-usage-id"
	cfg.OfficialUsageSecretKey = "panel-usage-secret-key"
	cfg.OfficialUsageRegion = "ap-shanghai"
	p := configuredPlugin(t, cfg, nil)
	state := p.buildPanelState()
	if !state.OfficialUsage.Enabled || !state.OfficialUsage.Configured || !state.OfficialUsage.CanQuery {
		t.Fatalf("official usage state = %#v", state.OfficialUsage)
	}
	body, _ := json.Marshal(state)
	for _, secret := range []string{"AKIDpanel-usage-id", "panel-usage-secret-key"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("panel state leaked official usage credential %q", secret)
		}
	}
}
