package cloudbase

import (
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxStatsModels     = 64
	maxStatsModelRunes = 128
)

type modelUsage struct {
	Requests         int64
	Successes        int64
	Failures         int64
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	LastRequestAt    time.Time
}

type modelUsageSnapshot struct {
	Model            string `json:"model"`
	Requests         int64  `json:"requests"`
	Successes        int64  `json:"successes"`
	Failures         int64  `json:"failures"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	LastRequestAt    string `json:"last_request_at,omitempty"`
}

type usageSnapshot struct {
	Requests         int64                `json:"requests"`
	Successes        int64                `json:"successes"`
	Failures         int64                `json:"failures"`
	PromptTokens     int64                `json:"prompt_tokens"`
	CompletionTokens int64                `json:"completion_tokens"`
	TotalTokens      int64                `json:"total_tokens"`
	LastRequestAt    string               `json:"last_request_at,omitempty"`
	LastError        string               `json:"last_error,omitempty"`
	Models           []modelUsageSnapshot `json:"models"`
}

// usageStats keeps only in-memory counters for this plugin load. It never
// claims to represent the official CloudBase resource-pack balance.
type usageStats struct {
	mu               sync.Mutex
	requests         int64
	successes        int64
	failures         int64
	promptTokens     int64
	completionTokens int64
	totalTokens      int64
	lastRequestAt    time.Time
	lastError        string
	models           map[string]*modelUsage
}

func newUsageStats() *usageStats {
	return &usageStats{models: make(map[string]*modelUsage)}
}

func (s *usageStats) reset() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = 0
	s.successes = 0
	s.failures = 0
	s.promptTokens = 0
	s.completionTokens = 0
	s.totalTokens = 0
	s.lastRequestAt = time.Time{}
	s.lastError = ""
	s.models = make(map[string]*modelUsage)
}

func (s *usageStats) recordSuccess(model string, prompt, completion, total int64, at time.Time) {
	if s == nil {
		return
	}
	if total <= 0 {
		total = prompt + completion
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	s.successes++
	s.promptTokens += prompt
	s.completionTokens += completion
	s.totalTokens += total
	s.lastRequestAt = at
	entry := s.modelEntryLocked(model)
	entry.Requests++
	entry.Successes++
	entry.PromptTokens += prompt
	entry.CompletionTokens += completion
	entry.TotalTokens += total
	entry.LastRequestAt = at
}

func (s *usageStats) recordFailure(model, errMsg string, at time.Time) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	s.failures++
	s.lastRequestAt = at
	s.lastError = truncateText(errMsg, maxMessageRunes)
	entry := s.modelEntryLocked(model)
	entry.Requests++
	entry.Failures++
	entry.LastRequestAt = at
}

func (s *usageStats) modelEntryLocked(model string) *modelUsage {
	model = normalizeUsageModel(model, maxStatsModelRunes)
	entry := s.models[model]
	if entry == nil && len(s.models) >= maxStatsModels {
		model = "(other)"
		entry = s.models[model]
	}
	if entry == nil {
		entry = &modelUsage{}
		s.models[model] = entry
	}
	return entry
}

func normalizeUsageModel(model string, maxRunes int) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "(unknown)"
	}
	if maxRunes > 0 {
		runes := []rune(model)
		if len(runes) > maxRunes {
			model = string(runes[:maxRunes]) + "…"
		}
	}
	return model
}

func (s *usageStats) snapshot() usageSnapshot {
	out := usageSnapshot{Models: []modelUsageSnapshot{}}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out.Requests = s.requests
	out.Successes = s.successes
	out.Failures = s.failures
	out.PromptTokens = s.promptTokens
	out.CompletionTokens = s.completionTokens
	out.TotalTokens = s.totalTokens
	out.LastError = s.lastError
	if !s.lastRequestAt.IsZero() {
		out.LastRequestAt = s.lastRequestAt.Format(time.RFC3339)
	}
	models := make([]modelUsageSnapshot, 0, len(s.models))
	for model, entry := range s.models {
		item := modelUsageSnapshot{
			Model:            model,
			Requests:         entry.Requests,
			Successes:        entry.Successes,
			Failures:         entry.Failures,
			PromptTokens:     entry.PromptTokens,
			CompletionTokens: entry.CompletionTokens,
			TotalTokens:      entry.TotalTokens,
		}
		if !entry.LastRequestAt.IsZero() {
			item.LastRequestAt = entry.LastRequestAt.Format(time.RFC3339)
		}
		models = append(models, item)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
	out.Models = models
	return out
}
