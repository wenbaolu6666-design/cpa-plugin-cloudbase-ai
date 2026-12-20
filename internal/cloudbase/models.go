package cloudbase

import (
	"strings"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

type modelDef struct {
	ID            string
	Name          string
	Description   string
	ContextLength int64
	InputLimit    int64
	OutputLimit   int64
	Vision        bool
	Tools         bool
	Thinking      bool
}

// phase-2 growth-plan text models. Keep this order stable for UI presentation.
var packTextModels = []modelDef{
	{
		ID:            "hy4-flash",
		Name:          "混元 4 Flash",
		Description:   "极速文本模型，支持图片输入、工具调用与深度思考（默认开启）",
		ContextLength: 1048576,
		InputLimit:    983040,
		OutputLimit:   65536,
		Vision:        true,
		Tools:         true,
		Thinking:      true,
	},
	{
		ID:            "hy4",
		Name:          "混元 4",
		Description:   "混元 4 主力模型，支持图片输入、工具调用与深度思考（默认开启）",
		ContextLength: 1048576,
		InputLimit:    983040,
		OutputLimit:   65536,
		Vision:        true,
		Tools:         true,
		Thinking:      true,
	},
	{
		ID:            "deepseek-v4.1-flash",
		Name:          "DeepSeek V4.1 Flash",
		Description:   "支持图片输入、工具调用和思考/非思考切换，适合编程与智能体任务",
		ContextLength: 1048576,
		InputLimit:    1048576,
		OutputLimit:   393216,
		Vision:        true,
		Tools:         true,
		Thinking:      true,
	},
	{
		ID:            "deepseek-v4.1-flash-1017",
		Name:          "DeepSeek V4.1 Flash 1017",
		Description:   "DeepSeek V4.1 Flash 的 1017 版本快照，支持图片输入、工具调用与思考模式",
		ContextLength: 1048576,
		InputLimit:    1048576,
		OutputLimit:   393216,
		Vision:        true,
		Tools:         true,
		Thinking:      true,
	},
}

type phaseModelSpec struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Offline bool   `json:"offline,omitempty"`
}

type phaseSpec struct {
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
}

var packPhases = []phaseSpec{
	{
		ID:              "phase1",
		Label:           "一期",
		Start:           "2026-01-01",
		End:             "2026-06-30",
		TokenQuota:      "1 亿",
		ImageQuota:      "1 万张",
		TokenQuotaValue: 100000000,
		ImageQuotaValue: 10000,
		TextModels: []phaseModelSpec{
			{ID: "hunyuan-2.0-thinking-20251109", Name: "混元 2.0 Thinking"},
			{ID: "hunyuan-2.0-instruct-20251111", Name: "混元 2.0 Instruct"},
			{ID: "hunyuan-turbos-latest", Name: "混元 Turbo S"},
			{ID: "hunyuan-t1-latest", Name: "混元 T1", Offline: true},
		},
		ImageModels: []phaseModelSpec{
			{ID: "hunyuan-image-v3.0-v1.0.4", Name: "混元生图 3.0"},
			{ID: "hunyuan-image", Name: "混元生图", Offline: true},
		},
	},
	{
		ID:              "phase2",
		Label:           "二期",
		Start:           "2026-07-01",
		End:             "2026-12-31",
		TokenQuota:      "10 亿",
		ImageQuota:      "10 万张",
		TokenQuotaValue: 1000000000,
		ImageQuotaValue: 100000,
		TextModels: []phaseModelSpec{
			{ID: "hy4-flash", Name: "混元 4 Flash"},
			{ID: "hy4", Name: "混元 4"},
			{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash"},
			{ID: "deepseek-v4.1-flash-1017", Name: "DeepSeek V4.1 Flash 1017"},
			{ID: "hy3-preview", Name: "混元 3 Preview", Offline: true},
			{ID: "hy4-preview", Name: "混元 4 Preview", Offline: true},
			{ID: "hy3", Name: "混元 3", Offline: true},
		},
		ImageModels: []phaseModelSpec{
			{ID: "hy-image-v3.5-preview", Name: "混元生图 3.5 Preview"},
			{ID: "HY-Image-3.0-Plus-4090-Tob-v1.0", Name: "混元生图 3.0 Plus", Offline: true},
			{ID: "HY-Image-v3.0-I2I-Tob-v1.0.1", Name: "混元生图 3.0 I2I", Offline: true},
		},
	},
}

type catalogModel struct {
	ExposedID  string
	UpstreamID string
	Def        *modelDef
	Extra      bool
}

var shanghaiLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func shanghaiTime(value time.Time) time.Time {
	return value.In(shanghaiLocation)
}

func effectiveModelPrefix(cfg Config) string {
	return strings.Trim(strings.TrimSpace(cfg.ModelPrefix), "/")
}

func exposedModelID(prefix, upstream string) string {
	prefix = strings.Trim(prefix, "/")
	if prefix == "" {
		return upstream
	}
	return prefix + "/" + upstream
}

func catalogModels(cfg Config) []catalogModel {
	prefix := effectiveModelPrefix(cfg)
	seen := make(map[string]struct{}, len(packTextModels)+len(cfg.ExtraModels))
	out := make([]catalogModel, 0, len(packTextModels)+len(cfg.ExtraModels))
	for index := range packTextModels {
		def := &packTextModels[index]
		seen[def.ID] = struct{}{}
		out = append(out, catalogModel{
			ExposedID:  exposedModelID(prefix, def.ID),
			UpstreamID: def.ID,
			Def:        def,
		})
	}
	for _, raw := range cfg.ExtraModels {
		upstream := strings.TrimSpace(raw)
		if prefix != "" && strings.HasPrefix(upstream, prefix+"/") {
			upstream = strings.TrimPrefix(upstream, prefix+"/")
		}
		if upstream == "" {
			continue
		}
		if _, exists := seen[upstream]; exists {
			continue
		}
		seen[upstream] = struct{}{}
		out = append(out, catalogModel{
			ExposedID:  exposedModelID(prefix, upstream),
			UpstreamID: upstream,
			Extra:      true,
		})
	}
	return out
}

func matchExposedModel(requested string, cfg Config) (catalogModel, bool) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return catalogModel{}, false
	}
	for _, model := range catalogModels(cfg) {
		if model.ExposedID == requested {
			return model, true
		}
	}
	return catalogModel{}, false
}

func resolveUpstreamModel(requested string, cfg Config) (catalogModel, bool) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return catalogModel{}, false
	}
	prefix := effectiveModelPrefix(cfg)
	cleaned := cleanModelName(requested, prefix)
	for _, model := range catalogModels(cfg) {
		if model.UpstreamID == cleaned || model.ExposedID == requested {
			return model, true
		}
	}
	return catalogModel{}, false
}

func cleanModelName(model, prefix string) string {
	model = strings.TrimSpace(model)
	prefix = strings.Trim(prefix, "/")
	if prefix != "" && strings.HasPrefix(model, prefix+"/") {
		return strings.TrimPrefix(model, prefix+"/")
	}
	return model
}

func modelInfoFor(model catalogModel) pluginapi.ModelInfo {
	info := pluginapi.ModelInfo{
		ID:                         model.ExposedID,
		Object:                     "model",
		OwnedBy:                    ProviderID,
		Type:                       "chat",
		Name:                       model.UpstreamID,
		SupportedGenerationMethods: []string{"chat"},
		SupportedOutputModalities:  []string{"text"},
	}
	if model.Def != nil {
		def := model.Def
		info.DisplayName = def.Name
		info.Description = def.Description
		info.ContextLength = def.ContextLength
		info.InputTokenLimit = def.InputLimit
		info.OutputTokenLimit = def.OutputLimit
		info.MaxCompletionTokens = def.OutputLimit
		modalities := []string{"text"}
		if def.Vision {
			modalities = append(modalities, "image")
		}
		info.SupportedInputModalities = modalities
		params := []string{
			"temperature", "top_p", "max_tokens", "max_completion_tokens",
			"stream", "response_format",
		}
		if def.Tools {
			params = append(params, "tools", "tool_choice")
		}
		if def.Thinking {
			params = append(params, "reasoning_effort", "thinking")
			info.Thinking = thinkingSupportForModel(def.ID)
		}
		info.SupportedParameters = params
		return info
	}
	info.DisplayName = model.UpstreamID
	info.Description = "CloudBase custom model; enable it in the console and use a resource-point plan if it is not part of the growth-plan exemption."
	info.SupportedInputModalities = []string{"text"}
	info.SupportedParameters = []string{
		"temperature", "top_p", "max_tokens", "max_completion_tokens",
		"stream", "response_format",
	}
	return info
}

func thinkingSupportForModel(id string) *pluginapi.ThinkingSupport {
	switch id {
	case "hy4-flash", "hy4":
		return &pluginapi.ThinkingSupport{
			Min:            0,
			Max:            0,
			ZeroAllowed:    false,
			DynamicAllowed: true,
			Levels:         []string{"none", "high"},
		}
	case "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017":
		return &pluginapi.ThinkingSupport{
			DynamicAllowed: true,
			Levels:         []string{"none", "low", "high", "max"},
		}
	default:
		return nil
	}
}

func staticModelsFor(cfg Config, rules []string) []pluginapi.ModelInfo {
	models := catalogModels(cfg)
	out := make([]pluginapi.ModelInfo, 0, len(models))
	for _, model := range models {
		info := modelInfoFor(model)
		if matchesAnyRule(info.ID, info.Name, rules) {
			continue
		}
		out = append(out, info)
	}
	return out
}

func exclusionRules(host pluginapi.HostConfigSummary) []string {
	if len(host.ExcludedModels) == 0 {
		return nil
	}
	var out []string
	for key, values := range host.ExcludedModels {
		if strings.EqualFold(strings.TrimSpace(key), ProviderID) {
			out = append(out, values...)
		}
	}
	return out
}

func matchesAnyRule(exposedID, upstreamID string, rules []string) bool {
	for _, pattern := range rules {
		if matchesModelPattern(exposedID, pattern) || matchesModelPattern(upstreamID, pattern) {
			return true
		}
	}
	return false
}

func matchesModelPattern(value, pattern string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	if value == "" || pattern == "" || pattern == "null" {
		return false
	}
	if !strings.Contains(pattern, "*") {
		return value == pattern
	}
	parts := strings.Split(pattern, "*")
	if prefix := parts[0]; prefix != "" {
		if !strings.HasPrefix(value, prefix) {
			return false
		}
		value = value[len(prefix):]
	}
	if suffix := parts[len(parts)-1]; suffix != "" {
		if !strings.HasSuffix(value, suffix) {
			return false
		}
		value = value[:len(value)-len(suffix)]
	}
	for _, part := range parts[1 : len(parts)-1] {
		if part == "" {
			continue
		}
		index := strings.Index(value, part)
		if index < 0 {
			return false
		}
		value = value[index+len(part):]
	}
	return true
}

func currentPhase(now time.Time) *phaseSpec {
	date := shanghaiTime(now).Format("2006-01-02")
	for index := range packPhases {
		phase := &packPhases[index]
		if date >= phase.Start && date <= phase.End {
			return phase
		}
	}
	return nil
}
