package pluginapi

import (
	"net/http"
	"net/url"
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
