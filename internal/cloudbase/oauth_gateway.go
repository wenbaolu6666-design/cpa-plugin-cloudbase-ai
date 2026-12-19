package cloudbase

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func newCloudBaseGatewayTC3Request(ctx context.Context, endpoint string, cred oauthCredential, body []byte, now time.Time) (*http.Request, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()))) {
		return nil, fmt.Errorf("invalid CloudBase gateway endpoint")
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	host := strings.ToLower(parsed.Host)
	contentType := "application/json"
	timestamp := now.Unix()
	utcDate := now.UTC().Format("2006-01-02")
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\nx-tc-action:\n"
	signedHeaders := "content-type;host;x-tc-action"
	canonicalRequest := "POST\n" + path + "\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + sha256Hex(body)
	scope := utcDate + "/" + tcbAPIService + "/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + fmt.Sprintf("%d", timestamp) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+cred.SecretKey), []byte(utcDate))
	secretService := hmacSHA256(secretDate, []byte(tcbAPIService))
	secretSigning := hmacSHA256(secretService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(secretSigning, []byte(stringToSign)))
	authorization := "TC3-HMAC-SHA256 Credential=" + cred.SecretID + "/" + scope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature + ", Timestamp=" + fmt.Sprintf("%d", timestamp)
	if strings.TrimSpace(cred.Token) != "" {
		authorization += ", Token=" + cred.Token
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Host = host
	request.Header.Set("Authorization", authorization)
	request.Header.Set("Content-Type", contentType)
	return request, nil
}
