package cloudbase

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginabi"
	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func TestStaticModelsCatalog(t *testing.T) {
	models := staticModelsFor(DefaultConfig().normalized(), nil)
	if len(models) != 4 {
		t.Fatalf("model count = %d, want 4", len(models))
	}
	wantIDs := []string{"cloudbase/hy4-flash", "cloudbase/hy4", "cloudbase/deepseek-v4.1-flash", "cloudbase/deepseek-v4.1-flash-1017"}
	for i, model := range models {
		if model.ID != wantIDs[i] {
			t.Fatalf("model[%d] ID = %q, want %q", i, model.ID, wantIDs[i])
		}
		if model.Name == "" || model.OwnedBy != ProviderID || model.Type != "chat" || model.Object != "model" {
			t.Fatalf("model metadata incomplete: %#v", model)
		}
		if len(model.SupportedInputModalities) != 2 || model.SupportedInputModalities[1] != "image" {
			t.Fatalf("model[%d] input modalities = %#v, want text+image", i, model.SupportedInputModalities)
		}
		if model.ContextLength != 1048576 {
			t.Fatalf("model[%d] context = %d, want 1048576", i, model.ContextLength)
		}
	}
	if models[0].OutputTokenLimit != 65536 || models[2].OutputTokenLimit != 393216 {
		t.Fatalf("unexpected output limits: hy4=%d deepseek=%d", models[0].OutputTokenLimit, models[2].OutputTokenLimit)
	}
	if models[0].Thinking == nil || len(models[0].Thinking.Levels) != 2 || models[0].Thinking.Levels[0] != "none" || models[0].Thinking.Levels[1] != "high" {
		t.Fatalf("hy4 thinking levels = %#v", models[0].Thinking)
	}
	if models[2].Thinking == nil || len(models[2].Thinking.Levels) != 4 || models[2].Thinking.Levels[0] != "none" || models[2].Thinking.Levels[3] != "max" {
		t.Fatalf("deepseek thinking levels = %#v", models[2].Thinking)
	}
}

func TestStaticModelsHiddenUntilConfigured(t *testing.T) {
	p := NewPlugin(nil)
	result, err := p.HandleMethod(pluginabi.MethodModelStatic, nil)
	if err != nil {
		t.Fatalf("unconfigured model static: %v", err)
	}
	if models := result.(pluginapi.ModelResponse).Models; len(models) != 0 {
		t.Fatalf("unconfigured static models = %#v, want empty", models)
	}
}

func TestStaticModelsHonorExclusions(t *testing.T) {
	rules := []string{"cloudbase/hy4-flash", "hy4", "cloudbase/deepseek*"}
	models := staticModelsFor(DefaultConfig().normalized(), rules)
	if len(models) != 0 {
		t.Fatalf("expected all models excluded, got %#v", models)
	}

	rules = []string{"cloudbase/deepseek-v4.1-flash-1017"}
	models = staticModelsFor(DefaultConfig().normalized(), rules)
	if len(models) != 3 {
		t.Fatalf("model count = %d, want 3", len(models))
	}
	for _, model := range models {
		if model.ID == "cloudbase/deepseek-v4.1-flash-1017" {
			t.Fatal("excluded model was not filtered")
		}
	}
}

func TestStaticModelsExtraModelsAndPrefix(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ModelPrefix = ""
	cfg.ExtraModels = []string{"glm-5.3", "deepseek/deepseek-flash", "hy4"}
	cfg = cfg.normalized()
	models := staticModelsFor(cfg, nil)
	if len(models) != 6 {
		t.Fatalf("model count = %d, want 6", len(models))
	}
	if models[0].ID != "hy4-flash" || models[4].ID != "glm-5.3" || models[5].ID != "deepseek/deepseek-flash" {
		t.Fatalf("unexpected model IDs: %#v", models)
	}
	if models[4].DisplayName != "glm-5.3" || models[4].ContextLength != 0 {
		t.Fatalf("unexpected extra model metadata: %#v", models[4])
	}
}

func TestModelRouteMatchesOnlyExposedModels(t *testing.T) {
	p := NewPlugin(nil)
	request := func(model string) pluginapi.ModelRouteResponse {
		raw, _ := json.Marshal(pluginapi.ModelRouteRequest{RequestedModel: model})
		result, err := p.HandleMethod(pluginabi.MethodModelRoute, raw)
		if err != nil {
			t.Fatalf("model route %q: %v", model, err)
		}
		return result.(pluginapi.ModelRouteResponse)
	}
	if resp := request("cloudbase/hy4-flash"); !resp.Handled || resp.TargetKind != pluginapi.ModelRouteTargetSelf {
		t.Fatalf("exposed model route = %#v", resp)
	}
	if resp := request("hy4-flash"); resp.Handled {
		t.Fatalf("bare upstream model must not be claimed: %#v", resp)
	}
	if resp := request("other/model"); resp.Handled {
		t.Fatalf("other model must not be handled: %#v", resp)
	}
}

func TestCurrentPhaseBoundaries(t *testing.T) {
	cases := []struct {
		date string
		want string
	}{
		{"2025-12-31", ""},
		{"2026-01-01", "phase1"},
		{"2026-06-30", "phase1"},
		{"2026-07-01", "phase2"},
		{"2026-12-15", "phase2"},
		{"2026-12-31", "phase2"},
		{"2027-01-01", ""},
	}
	for _, tc := range cases {
		parsed, err := time.ParseInLocation("2006-01-02", tc.date, time.Local)
		if err != nil {
			t.Fatalf("parse date %q: %v", tc.date, err)
		}
		phase := currentPhase(parsed)
		got := ""
		if phase != nil {
			got = phase.ID
		}
		if got != tc.want {
			t.Fatalf("currentPhase(%s) = %q, want %q", tc.date, got, tc.want)
		}
	}
}

func TestResolveUpstreamModel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ExtraModels = []string{"glm-5.3"}
	cfg = cfg.normalized()
	cases := []struct {
		requested string
		want      string
		ok        bool
	}{
		{"cloudbase/hy4-flash", "hy4-flash", true},
		{"hy4-flash", "hy4-flash", true},
		{"cloudbase/glm-5.3", "glm-5.3", true},
		{"cloudbase/unknown", "", false},
	}
	for _, tc := range cases {
		model, ok := resolveUpstreamModel(tc.requested, cfg)
		if ok != tc.ok || (ok && model.UpstreamID != tc.want) {
			t.Fatalf("resolveUpstreamModel(%q) = %#v, %v; want %q, %v", tc.requested, model, ok, tc.want, tc.ok)
		}
	}
}
