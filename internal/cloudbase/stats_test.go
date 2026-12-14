package cloudbase

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestUsageStatsBoundedModelCardinality(t *testing.T) {
	stats := newUsageStats()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, shanghaiLocation)
	for i := 0; i < 200; i++ {
		stats.recordFailure(fmt.Sprintf("unknown-model-%03d-%s", i, strings.Repeat("x", 400)), "bad model", now)
	}
	snap := stats.snapshot()
	if len(snap.Models) > maxStatsModels+1 {
		t.Fatalf("model entries = %d, want <= %d", len(snap.Models), maxStatsModels+1)
	}
	for _, model := range snap.Models {
		if runes := []rune(model.Model); len(runes) > maxStatsModelRunes+1 {
			t.Fatalf("model label is too long: %d runes", len(runes))
		}
	}
	if len([]rune(snap.LastError)) > maxMessageRunes+3 {
		t.Fatalf("last error is too long: %d runes", len([]rune(snap.LastError)))
	}
}

func TestUsageStatsSnapshotAndReset(t *testing.T) {
	stats := newUsageStats()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, shanghaiLocation)
	stats.recordSuccess("cloudbase/hy4", 5, 7, 0, now)
	stats.recordFailure("cloudbase/hy4", "error", now.Add(time.Second))
	snap := stats.snapshot()
	if snap.Requests != 2 || snap.Successes != 1 || snap.Failures != 1 || snap.PromptTokens != 5 || snap.CompletionTokens != 7 || snap.TotalTokens != 12 {
		t.Fatalf("snapshot = %#v", snap)
	}
	stats.reset()
	if got := stats.snapshot(); got.Requests != 0 || len(got.Models) != 0 || got.LastError != "" {
		t.Fatalf("reset snapshot = %#v", got)
	}
}
