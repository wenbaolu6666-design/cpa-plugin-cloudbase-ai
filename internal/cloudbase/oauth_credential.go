package cloudbase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func credentialFromOAuthMap(data map[string]any, site string, now time.Time) (oauthCredential, error) {
	if nested, ok := mapValue(data, "credential"); ok {
		if nestedMap, okMap := nested.(map[string]any); okMap {
			data = nestedMap
		}
	}
	cred := oauthCredential{Type: ProviderID, Provider: ProviderID, AuthKind: "oauth", Region: normalizeOAuthSite(site)}
	overlayOAuthMap(&cred, data, now)
	if err := cred.validateToken(); err != nil {
		return oauthCredential{}, err
	}
	return cred, nil
}

func overlayOAuthMap(cred *oauthCredential, data map[string]any, now time.Time) {
	if cred == nil || len(data) == 0 {
		return
	}
	assign := func(value string) string { return strings.TrimSpace(value) }
	if value := assign(oauthString(mapValue(data, "secretId", "tmpSecretId", "secret_id"))); value != "" {
		cred.SecretID = value
	}
	if value := assign(oauthString(mapValue(data, "secretKey", "tmpSecretKey", "secret_key"))); value != "" {
		cred.SecretKey = value
	}
	if value := assign(oauthString(mapValue(data, "token", "tmpToken", "sessionToken"))); value != "" {
		cred.Token = value
	}
	if value := oauthInt64(mapValue(data, "accessTokenExpired", "tmpExpired", "tokenExpired", "access_token_expired")); value > 0 {
		cred.AccessTokenExpired = normalizeOAuthMillis(value)
	}
	if value := oauthInt64(mapValue(data, "expired", "refreshTokenExpired")); value > 0 {
		cred.Expired = normalizeOAuthMillis(value)
	}
	if value := oauthInt64(mapValue(data, "authTime", "auth_time")); value > 0 {
		cred.AuthTime = normalizeOAuthMillis(value)
	}
	if value := assign(oauthString(mapValue(data, "refreshToken", "refresh_token"))); value != "" {
		cred.RefreshToken = value
	}
	if value := assign(oauthString(mapValue(data, "uin", "UIN"))); value != "" {
		cred.UIN = value
	}
	if value := assign(oauthString(mapValue(data, "hash"))); value != "" {
		cred.Hash = value
	}
	if value := assign(oauthString(mapValue(data, "envId", "env_id"))); value != "" {
		cred.EnvID = value
	}
	if value := assign(oauthString(mapValue(data, "envName", "env_name", "envAlias", "alias"))); value != "" {
		cred.EnvName = value
	}
	if value := assign(oauthString(mapValue(data, "envRegion", "env_region"))); value != "" {
		cred.EnvRegion = value
	}
	if value := assign(oauthString(mapValue(data, "region", "site"))); value != "" {
		if strings.EqualFold(value, "cn") || strings.EqualFold(value, "intl") {
			cred.Region = normalizeOAuthSite(value)
		} else if cred.EnvRegion == "" && strings.HasPrefix(strings.ToLower(value), "ap-") {
			cred.EnvRegion = strings.ToLower(value)
		}
	}
	if value := assign(oauthString(mapValue(data, "authSource", "auth_source"))); value != "" {
		cred.AuthSource = value
	}
	if value := assign(oauthString(mapValue(data, "label"))); value != "" {
		cred.Label = value
	}
	if value := assign(oauthString(mapValue(data, "type"))); value != "" && strings.EqualFold(value, ProviderID) {
		cred.Type = ProviderID
		cred.Provider = ProviderID
	}
	if value := assign(oauthString(mapValue(data, "authKind", "auth_kind"))); value != "" {
		cred.AuthKind = value
	}
	if now.IsZero() {
		now = time.Now()
	}
	if cred.AccessTokenExpired == 0 {
		cred.AccessTokenExpired = now.Add(2 * time.Hour).UnixMilli()
	}
	if cred.Expired == 0 {
		cred.Expired = now.Add(30 * 24 * time.Hour).UnixMilli()
	}
	if cred.AuthTime == 0 {
		cred.AuthTime = now.UnixMilli()
	}
	if cred.Hash == "" {
		cred.Hash = oauthDeviceIdentity().Hash
	}
}

func normalizeOAuthMillis(value int64) int64 {
	if value > 0 && value < 1_000_000_000_000 {
		return value * 1000
	}
	return value
}

func (c oauthCredential) validateToken() error {
	if strings.TrimSpace(c.SecretID) == "" || strings.TrimSpace(c.SecretKey) == "" || strings.TrimSpace(c.Token) == "" {
		return errors.New("CloudBase OAuth credential is incomplete")
	}
	if site := normalizeOAuthSite(c.Region); site != "cn" && site != "intl" {
		return fmt.Errorf("unsupported CloudBase site %q", c.Region)
	}
	return nil
}

func (c oauthCredential) validate() error {
	if err := c.validateToken(); err != nil {
		return err
	}
	return validateEnvID(strings.TrimSpace(c.EnvID))
}

func parseOAuthCredential(raw []byte) (oauthCredential, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return oauthCredential{}, errors.New("empty CloudBase OAuth credential")
	}
	data, err := decodeOAuthJSONMap(raw)
	if err != nil {
		return oauthCredential{}, fmt.Errorf("invalid CloudBase OAuth credential: %w", err)
	}
	if nested, ok := mapValue(data, "credential"); ok {
		if nestedMap, okMap := nested.(map[string]any); okMap {
			data = nestedMap
		}
	}
	cred := oauthCredential{}
	overlayOAuthMap(&cred, data, time.Now())
	if cred.Type != "" && !strings.EqualFold(cred.Type, ProviderID) {
		return oauthCredential{}, errors.New("credential is not for cloudbase-ai")
	}
	if cred.Provider != "" && !strings.EqualFold(cred.Provider, ProviderID) {
		return oauthCredential{}, errors.New("credential is not for cloudbase-ai")
	}
	cred.Type = ProviderID
	cred.Provider = ProviderID
	cred.AuthKind = "oauth"
	cred.Region = normalizeOAuthSite(cred.Region)
	if err := cred.validate(); err != nil {
		return oauthCredential{}, err
	}
	return cred, nil
}

func (c oauthCredential) needsRefresh(now time.Time) bool {
	return c.AccessTokenExpired > 0 && now.Add(oauthRefreshSkew).UnixMilli() >= c.AccessTokenExpired
}

func (c oauthCredential) refreshAt() time.Time {
	if c.AccessTokenExpired <= 0 {
		return time.Now().UTC().Add(50 * time.Minute)
	}
	target := time.UnixMilli(c.AccessTokenExpired).UTC().Add(-oauthRefreshSkew)
	if target.Before(time.Now().UTC()) {
		return time.Now().UTC()
	}
	return target
}

func oauthAuthID(c oauthCredential) string {
	seed := strings.TrimSpace(c.UIN)
	envID := strings.TrimSpace(c.EnvID)
	if seed == "" {
		seed = envID + "|" + normalizeOAuthSite(c.Region)
	}
	sum := sha256.Sum256([]byte(seed + "|" + envID + "|" + normalizeOAuthSite(c.Region)))
	return ProviderID + "-" + hex.EncodeToString(sum[:12])
}

func oauthLabel(c oauthCredential) string {
	if label := strings.TrimSpace(c.Label); label != "" {
		return label
	}
	envID := strings.TrimSpace(c.EnvID)
	if name := strings.TrimSpace(c.EnvName); name != "" {
		return "CloudBase · " + name + " (" + envID + ")"
	}
	return "CloudBase · " + envID
}

func oauthRefreshCacheKey(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func adoptOAuthRefresh(current, refreshed oauthCredential) oauthCredential {
	next := current
	for _, pair := range [][2]*string{
		{&next.SecretID, &refreshed.SecretID}, {&next.SecretKey, &refreshed.SecretKey},
		{&next.Token, &refreshed.Token}, {&next.RefreshToken, &refreshed.RefreshToken},
		{&next.UIN, &refreshed.UIN}, {&next.Hash, &refreshed.Hash},
		{&next.AuthSource, &refreshed.AuthSource}, {&next.Label, &refreshed.Label},
	} {
		if value := strings.TrimSpace(*pair[1]); value != "" {
			*pair[0] = value
		}
	}
	if refreshed.AccessTokenExpired > 0 {
		next.AccessTokenExpired = refreshed.AccessTokenExpired
	}
	if refreshed.Expired > 0 {
		next.Expired = refreshed.Expired
	}
	if refreshed.AuthTime > 0 {
		next.AuthTime = refreshed.AuthTime
	}
	next.Type, next.Provider, next.AuthKind = ProviderID, ProviderID, "oauth"
	next.Region = normalizeOAuthSite(current.Region)
	if next.EnvID == "" {
		next.EnvID = refreshed.EnvID
	}
	if next.EnvName == "" {
		next.EnvName = refreshed.EnvName
	}
	if next.EnvRegion == "" {
		next.EnvRegion = refreshed.EnvRegion
	}
	return next
}

func (p *Plugin) refreshOAuthCredential(ctx context.Context, authID string, current oauthCredential) (oauthCredential, error) {
	if strings.TrimSpace(current.RefreshToken) == "" {
		return current, errOAuthReauthRequired
	}
	key := oauthRefreshCacheKey(current.RefreshToken)
	now := p.now()
	p.oauthRefreshMu.Lock()
	if recent, ok := p.oauthRecent[key]; ok && now.Sub(recent.createdAt) < oauthRefreshCacheTTL {
		next := adoptOAuthRefresh(current, recent.cred)
		p.oauthRefreshMu.Unlock()
		return next, nil
	}
	if flight := p.oauthRefreshes[key]; flight != nil {
		p.oauthRefreshMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return current, flight.err
			}
			return adoptOAuthRefresh(current, flight.cred), nil
		case <-ctx.Done():
			return current, ctx.Err()
		}
	}
	flight := &oauthRefreshFlight{done: make(chan struct{})}
	if p.oauthRefreshes == nil {
		p.oauthRefreshes = make(map[string]*oauthRefreshFlight)
	}
	p.oauthRefreshes[key] = flight
	p.oauthRefreshMu.Unlock()
	next, err := p.callOAuthRefresh(ctx, current)
	p.oauthRefreshMu.Lock()
	if err == nil {
		flight.cred = next
		if p.oauthRecent == nil {
			p.oauthRecent = make(map[string]recentOAuthRefresh)
		}
		p.oauthRecent[key] = recentOAuthRefresh{cred: next, createdAt: p.now()}
		for recentKey, item := range p.oauthRecent {
			if p.now().Sub(item.createdAt) > oauthRefreshCacheTTL {
				delete(p.oauthRecent, recentKey)
			}
		}
		for len(p.oauthRecent) > 64 {
			for recentKey := range p.oauthRecent {
				delete(p.oauthRecent, recentKey)
				break
			}
		}
	} else {
		flight.err = err
	}
	delete(p.oauthRefreshes, key)
	close(flight.done)
	p.oauthRefreshMu.Unlock()
	if err != nil {
		return current, err
	}
	return adoptOAuthRefresh(current, next), nil
}

func (p *Plugin) callOAuthRefresh(ctx context.Context, current oauthCredential) (oauthCredential, error) {
	payload := map[string]any{
		"tmpSecretId": current.SecretID, "tmpSecretKey": current.SecretKey, "tmpToken": current.Token,
		"tmpExpired": current.AccessTokenExpired, "expired": current.Expired, "authTime": current.AuthTime,
		"refreshToken": current.RefreshToken, "uin": current.UIN, "hash": current.Hash, "envId": current.EnvID,
	}
	if current.AuthSource != "" {
		payload["authSource"] = current.AuthSource
	}
	status, body, err := p.postOAuthJSON(ctx, p.oauthRefreshAPI(), payload)
	if err != nil {
		return current, fmt.Errorf("CloudBase token refresh failed: %w", err)
	}
	if status == 401 || status == 403 {
		return current, fmt.Errorf("%w: HTTP %d", errOAuthReauthRequired, status)
	}
	if status >= 500 || status == http.StatusTooManyRequests {
		return current, fmt.Errorf("CloudBase token refresh returned HTTP %d", status)
	}
	data, err := decodeOAuthJSONMap(body)
	if err != nil {
		return current, fmt.Errorf("CloudBase token refresh returned invalid JSON")
	}
	if code, ok := mapValue(data, "code"); ok {
		codeText := oauthString(code)
		if codeText != "0" && !strings.EqualFold(codeText, "NORMAL") {
			message := oauthString(mapValue(data, "message", "msg"))
			if message == "" {
				message = "code " + codeText
			}
			message = redactOAuthMessage(message, current)
			if isTerminalOAuthError(codeText, message) {
				return current, fmt.Errorf("%w: %s", errOAuthReauthRequired, message)
			}
			return current, fmt.Errorf("CloudBase token refresh failed: %s", message)
		}
	}
	nextData, ok := mapValue(data, "data")
	nextMap, okMap := nextData.(map[string]any)
	if !ok || !okMap {
		return current, fmt.Errorf("CloudBase token refresh response has no data")
	}
	next := current
	overlayOAuthMap(&next, nextMap, p.now())
	next.Type, next.Provider, next.AuthKind = ProviderID, ProviderID, "oauth"
	if next.Region == "" {
		next.Region = current.Region
	}
	if next.EnvID == "" {
		next.EnvID = current.EnvID
	}
	if next.EnvRegion == "" {
		next.EnvRegion = current.EnvRegion
	}
	if err := next.validate(); err != nil {
		return current, fmt.Errorf("CloudBase token refresh returned invalid credential: %w", err)
	}
	return next, nil
}

func isTerminalOAuthError(code, message string) bool {
	combined := strings.ToLower(code + " " + message)
	for _, token := range []string{"auth_fail", "getroleerror", "unauthorized", "accessdenied", "invalid_token", "token_expired", "expired"} {
		if strings.Contains(combined, token) {
			return true
		}
	}
	return false
}

func redactOAuthMessage(text string, cred oauthCredential) string {
	result := strings.TrimSpace(text)
	for _, secret := range []string{cred.SecretID, cred.SecretKey, cred.Token, cred.RefreshToken} {
		if secret != "" {
			result = strings.ReplaceAll(result, secret, "[REDACTED]")
		}
	}
	return result
}

func mapValue(values map[string]any, keys ...string) (any, bool) {
	if len(values) == 0 {
		return nil, false
	}
	for _, key := range keys {
		if value, ok := values[key]; ok {
			return value, true
		}
	}
	normalized := make(map[string]any, len(values))
	for key, value := range values {
		normalized[normalizeMapKey(key)] = value
	}
	for _, key := range keys {
		if value, ok := normalized[normalizeMapKey(key)]; ok {
			return value, true
		}
	}
	return nil, false
}

func normalizeMapKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	key = strings.ReplaceAll(key, "_", "")
	key = strings.ReplaceAll(key, "-", "")
	return key
}

func oauthString(value any, _ ...bool) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return scalarString(typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case bool:
		return fmt.Sprintf("%t", typed)
	case json.RawMessage:
		var out string
		if json.Unmarshal(typed, &out) == nil {
			return out
		}
	}
	return ""
}

func oauthInt64(value any, _ ...bool) int64 {
	switch typed := value.(type) {
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer
		}
		if floating, err := typed.Float64(); err == nil {
			return int64(floating)
		}
	case float64:
		return int64(typed)
	case int64:
		return typed
	case int:
		return int64(typed)
	case string:
		var integer int64
		if _, err := fmt.Sscan(strings.TrimSpace(typed), &integer); err == nil {
			return integer
		}
	}
	return 0
}
