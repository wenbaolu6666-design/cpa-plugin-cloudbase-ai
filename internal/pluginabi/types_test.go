package pluginabi

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestErrorEnvelopeForPreservesRetryMetadata(t *testing.T) {
	pluginErr := NewError("rate_limited", "slow down", 429)
	pluginErr.Retryable = true
	pluginErr.RetryAfterSeconds = 17
	raw, err := ErrorEnvelopeFor(fmt.Errorf("wrapped: %w", pluginErr))
	if err != nil {
		t.Fatalf("ErrorEnvelopeFor: %v", err)
	}
	var envelope Envelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if envelope.OK || envelope.Error == nil {
		t.Fatalf("envelope = %#v", envelope)
	}
	if envelope.Error.Code != "rate_limited" || envelope.Error.HTTPStatus != 429 || !envelope.Error.Retryable || envelope.Error.RetryAfterSeconds != 17 {
		t.Fatalf("error fields lost: %#v", envelope.Error)
	}
}

func TestErrorEnvelopeForPlainError(t *testing.T) {
	raw, err := ErrorEnvelopeFor(fmt.Errorf("boom"))
	if err != nil {
		t.Fatalf("ErrorEnvelopeFor: %v", err)
	}
	var envelope Envelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if envelope.OK || envelope.Error == nil || envelope.Error.Code != "plugin_error" || envelope.Error.Message != "boom" {
		t.Fatalf("envelope = %#v", envelope)
	}
}
