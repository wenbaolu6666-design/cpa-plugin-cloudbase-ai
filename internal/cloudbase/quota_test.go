package cloudbase

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wenbaolu6666-design/cpa-plugin-cloudbase-ai/internal/pluginapi"
)

func TestQuotaFetchUsesOAuthCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-TC-Token"); got != "oauth-session-token" {
			t.Errorf("X-TC-Token = %q", got)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=AKIDoauth-test/") {
			t.Errorf("unexpected Authorization: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("X-TC-Action") {
		case "DescribeEnvPostpayPackage":
			_, _ = io.WriteString(w, `{"Response":{"MetricUsedList":[{"ResourceType":"TOKEN","MetricName":"Token","TotalValue":1000000000,"LeftValue":750000000},{"ResourceType":"AI_IMAGE","MetricName":"ImageNum","TotalValue":100000,"LeftValue":50000}],"RequestId":"package-1"}}`)
		case "DescribeEnvAccountCircle":
			_, _ = io.WriteString(w, `{"Response":{"StartTime":"2026-12-07 00:00:00","EndTime":"2027-01-06 23:59:59","RequestId":"circle-1"}}`)
		case "DescribeCreditsUsage":
			_, _ = io.WriteString(w, `{"Response":{"DeductValue":12.5,"PackageDeductValue":3.25,"ReportValue":0.5,"HistoryDeducted":1.25,"RequestId":"credits-1"}}`)
		case "DescribeCurveData":
			_, _ = io.WriteString(w, `{"Response":{"Period":3600,"Values":[100,200],"NewValues":[200.5,299.5],"RequestId":"curve-1"}}`)
		default:
			t.Errorf("unexpected action %q", r.Header.Get("X-TC-Action"))
		}
	}))
	defer server.Close()

	cred := oauthCredential{
		Type:               ProviderID,
		Provider:           ProviderID,
		AuthKind:           "oauth",
		Region:             "cn",
		SecretID:           "AKIDoauth-test",
		SecretKey:          "oauth-secret-key",
		Token:              "oauth-session-token",
		AccessTokenExpired: time.Now().Add(time.Hour).UnixMilli(),
		Expired:            time.Now().Add(24 * time.Hour).UnixMilli(),
		EnvID:              "prod-quota",
		EnvRegion:          "ap-shanghai",
	}
	storage, err := json.Marshal(cred)
	if err != nil {
		t.Fatalf("marshal credential: %v", err)
	}
	request, err := json.Marshal(pluginapi.QuotaFetchRequest{Provider: ProviderID, StorageJSON: storage})
	if err != nil {
		t.Fatalf("marshal quota request: %v", err)
	}
	p := NewPlugin(nil)
	p.usageEndpoint = server.URL
	p.nowFn = func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, shanghaiLocation) }
	response, err := p.fetchQuota(request)
	if err != nil {
		t.Fatalf("fetch quota: %v", err)
	}
	if response.Subscription == nil || response.Subscription.Plan != "CloudBase AI" || len(response.Summary) != 13 {
		t.Fatalf("quota response = %#v", response)
	}
	if response.Summary[0].Value != 750000000 || response.Summary[3].Value != 50000 || response.Summary[6].Value != 500 || response.Summary[9].Value != 12.5 || response.Summary[10].Value != 3.25 {
		t.Fatalf("quota metrics = %#v", response.Summary)
	}
	if len(response.Groups) != 1 || len(response.Groups[0].Buckets) != 2 || response.Groups[0].Buckets[0].RemainingFraction != 0.75 || response.Groups[0].Buckets[1].RemainingFraction != 0.5 {
		t.Fatalf("quota groups = %#v", response.Groups)
	}
	encoded, _ := json.Marshal(response)
	if strings.Contains(string(encoded), "oauth-secret-key") || strings.Contains(string(encoded), "oauth-session-token") || strings.Contains(string(encoded), "AKIDoauth-test") {
		t.Fatalf("quota response leaked credentials: %s", encoded)
	}
}

func TestQuotaFetchRejectsInvalidCredential(t *testing.T) {
	p := NewPlugin(nil)
	request, _ := json.Marshal(pluginapi.QuotaFetchRequest{Provider: ProviderID, StorageJSON: []byte(`{}`)})
	_, err := p.fetchQuota(request)
	if err == nil || !strings.Contains(err.Error(), "重新授权") {
		t.Fatalf("error = %v", err)
	}
}
