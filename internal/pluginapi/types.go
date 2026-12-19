package pluginapi

import (
	"net/http"
	"net/url"
	"time"
)

const SchemaVersion uint32 = 10

type Metadata struct {
	Name             string
	Version          string
	Author           string
	GitHubRepository string
	Logo             string
	ConfigFields     []ConfigField
}

type ConfigFieldType string

const (
	ConfigFieldTypeString  ConfigFieldType = "string"
	ConfigFieldTypeNumber  ConfigFieldType = "number"
	ConfigFieldTypeInteger ConfigFieldType = "integer"
	ConfigFieldTypeBoolean ConfigFieldType = "boolean"
	ConfigFieldTypeEnum    ConfigFieldType = "enum"
	ConfigFieldTypeArray   ConfigFieldType = "array"
	ConfigFieldTypeObject  ConfigFieldType = "object"
)

type ConfigField struct {
	Name        string
	Type        ConfigFieldType
	Default     any
	EnumValues  []string
	Description string
}

type ExecutorModelScope string

const (
	ExecutorModelScopeBoth   ExecutorModelScope = "both"
	ExecutorModelScopeStatic ExecutorModelScope = "static"
	ExecutorModelScopeOAuth  ExecutorModelScope = "oauth"
)

type ModelInfo struct {
	ID                         string
	Object                     string
	Created                    int64
	OwnedBy                    string
	Type                       string
	DisplayName                string
	Name                       string
	Version                    string
	Description                string
	InputTokenLimit            int64
	OutputTokenLimit           int64
	SupportedGenerationMethods []string
	ContextLength              int64
	MaxCompletionTokens        int64
	SupportedParameters        []string
	SupportedInputModalities   []string
	SupportedOutputModalities  []string
	Thinking                   *ThinkingSupport
	UserDefined                bool
}

type ThinkingSupport struct {
	Min            int
	Max            int
	ZeroAllowed    bool
	DynamicAllowed bool
	DisableType    string
	Levels         []string
}

type HostConfigSummary struct {
	AuthDir          string
	ProxyURL         string
	ForceModelPrefix bool
	OAuthModelAlias  map[string][]ModelAlias
	ExcludedModels   map[string][]string
}

type ModelAlias struct {
	Name  string
	Alias string
}

type StaticModelRequest struct {
	Plugin              Metadata
	Host                HostConfigSummary
	MultiProviderModels bool `json:"multi_provider_models,omitempty"`
}

type ModelResponse struct {
	Provider string
	Models   []ModelInfo
}

type ModelRouteRequest struct {
	Plugin             Metadata
	PluginID           string
	SourceFormat       string
	RequestedModel     string
	Stream             bool
	Headers            http.Header
	Query              url.Values
	Body               []byte
	Metadata           map[string]any
	AvailableProviders []string
}

type ModelRouteTargetKind string

const (
	ModelRouteTargetSelf     ModelRouteTargetKind = "self"
	ModelRouteTargetExecutor ModelRouteTargetKind = "executor"
	ModelRouteTargetProvider ModelRouteTargetKind = "provider"
)

type ModelRouteResponse struct {
	Handled     bool
	TargetKind  ModelRouteTargetKind
	Target      string
	TargetModel string
	Reason      string
}

type AuthData struct {
	Provider         string
	ID               string
	FileName         string
	Label            string
	Prefix           string
	ProxyURL         string
	Disabled         bool
	StorageJSON      []byte
	Metadata         map[string]any
	Attributes       map[string]string
	NextRefreshAfter time.Time
}

type AuthParseRequest struct {
	Provider string
	Path     string
	FileName string
	RawJSON  []byte
	Host     HostConfigSummary
}

type AuthParseResponse struct {
	Handled bool
	Auth    AuthData
	Auths   []AuthData
}

type AuthProviderEntry struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name,omitempty"`
	Logo       string `json:"logo,omitempty"`
}

type AuthLoginStartRequest struct {
	Provider string
	BaseURL  string
	Host     HostConfigSummary
	Metadata map[string]any
}

type AuthLoginStartResponse struct {
	Provider  string
	URL       string
	State     string
	ExpiresAt time.Time
	Metadata  map[string]any
}

type AuthLoginStatus string

const (
	AuthLoginStatusPending AuthLoginStatus = "pending"
	AuthLoginStatusSuccess AuthLoginStatus = "success"
	AuthLoginStatusError   AuthLoginStatus = "error"
)

type AuthLoginPollRequest struct {
	Provider string
	State    string
	Host     HostConfigSummary
	Metadata map[string]any
}

type AuthLoginPollResponse struct {
	Status  AuthLoginStatus
	Message string
	Auth    AuthData
	Auths   []AuthData
}

type AuthRefreshRequest struct {
	AuthID       string
	AuthProvider string
	StorageJSON  []byte
	Metadata     map[string]any
	Attributes   map[string]string
	Host         HostConfigSummary
}

type AuthRefreshResponse struct {
	Auth             AuthData
	NextRefreshAfter time.Time
}

type HostAuthFileEntry struct {
	ID          string    `json:"id,omitempty"`
	AuthIndex   string    `json:"auth_index,omitempty"`
	Name        string    `json:"name"`
	Type        string    `json:"type,omitempty"`
	Provider    string    `json:"provider,omitempty"`
	Label       string    `json:"label,omitempty"`
	Status      string    `json:"status,omitempty"`
	Disabled    bool      `json:"disabled,omitempty"`
	Unavailable bool      `json:"unavailable,omitempty"`
	Path        string    `json:"path,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

type HostAuthListResponse struct {
	Files []HostAuthFileEntry `json:"files"`
}

type AuthModelRequest struct {
	Plugin       Metadata
	AuthID       string
	AuthProvider string
	StorageJSON  []byte
	Metadata     map[string]any
	Attributes   map[string]string
	Host         HostConfigSummary
}

type ExecutorRequest struct {
	AuthID          string
	AuthProvider    string
	Model           string
	Format          string
	Stream          bool
	Alt             string
	Headers         http.Header
	Query           url.Values
	OriginalRequest []byte
	SourceFormat    string
	Payload         []byte
	Metadata        map[string]any
	StorageJSON     []byte
	AuthMetadata    map[string]any
	AuthAttributes  map[string]string
}

type ExecutorResponse struct {
	Payload  []byte
	Headers  http.Header
	Metadata map[string]any
}

type QuotaDescribeResponse struct {
	SupportedProviders []string `json:"supported_providers,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportsReset      bool     `json:"supports_reset,omitempty"`
}

type QuotaFetchRequest struct {
	AuthIndex   string            `json:"auth_index"`
	AuthID      string            `json:"auth_id"`
	Provider    string            `json:"provider"`
	StorageJSON []byte            `json:"storage_json,omitempty"`
	Metadata    map[string]any    `json:"metadata,omitempty"`
	Attributes  map[string]string `json:"attributes,omitempty"`
	Host        HostConfigSummary `json:"host,omitempty"`
}

type QuotaSubscription struct {
	Plan     string `json:"plan,omitempty"`
	TierName string `json:"tierName,omitempty"`
	TierID   string `json:"tierId,omitempty"`
}

type QuotaGroup struct {
	DisplayName string        `json:"displayName,omitempty"`
	Buckets     []QuotaBucket `json:"buckets,omitempty"`
}

type QuotaBucket struct {
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
	Description       string  `json:"description,omitempty"`
}

type QuotaMetric struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Value    float64 `json:"value"`
	Unit     string  `json:"unit,omitempty"`
	Format   string  `json:"format,omitempty"`
	Currency string  `json:"currency,omitempty"`
}

type QuotaFetchResponse struct {
	Subscription       *QuotaSubscription `json:"subscription,omitempty"`
	Summary            []QuotaMetric      `json:"summary,omitempty"`
	ServerTimeOffsetMs int64              `json:"serverTimeOffsetMs,omitempty"`
	Groups             []QuotaGroup       `json:"groups,omitempty"`
}

type ManagementRegistrationResponse struct {
	Routes    []ManagementRoute `json:"routes,omitempty"`
	Resources []ResourceRoute   `json:"resources,omitempty"`
}

type ManagementRegistrationRequest struct {
	Plugin           Metadata
	BasePath         string
	ResourceBasePath string
}

type ManagementRoute struct {
	Method      string `json:"method,omitempty"`
	Path        string `json:"path,omitempty"`
	Menu        string `json:"menu,omitempty"`
	Description string `json:"description,omitempty"`
}

type ResourceRoute struct {
	Path        string `json:"path,omitempty"`
	Menu        string `json:"menu,omitempty"`
	Description string `json:"description,omitempty"`
}

type ManagementRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Query   url.Values
	Body    []byte
}

type ManagementResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}
