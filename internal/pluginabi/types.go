package pluginabi

import (
	"encoding/json"
	"errors"
)

const (
	ABIVersion    uint32 = 1
	SchemaVersion uint32 = 10
)

const (
	MethodPluginRegister    = "plugin.register"
	MethodPluginQuiesce     = "plugin.quiesce"
	MethodPluginReconfigure = "plugin.reconfigure"
	MethodPluginShutdown    = "plugin.shutdown"

	MethodModelStatic  = "model.static"
	MethodModelForAuth = "model.for_auth"
	MethodModelRoute   = "model.route"

	MethodAuthIdentifier = "auth.identifier"
	MethodAuthParse      = "auth.parse"
	MethodAuthLoginStart = "auth.login.start"
	MethodAuthLoginPoll  = "auth.login.poll"
	MethodAuthRefresh    = "auth.refresh"

	MethodExecutorIdentifier    = "executor.identifier"
	MethodExecutorExecute       = "executor.execute"
	MethodExecutorExecuteStream = "executor.execute_stream"
	MethodExecutorCountTokens   = "executor.count_tokens"
	MethodExecutorHTTPRequest   = "executor.http_request"

	MethodManagementRegister = "management.register"
	MethodManagementHandle   = "management.handle"

	MethodQuotaIdentifier = "quota.identifier"
	MethodQuotaDescribe   = "quota.describe"
	MethodQuotaFetch      = "quota.fetch"
	MethodQuotaReset      = "quota.reset"

	MethodHostStreamEmit  = "host.stream.emit"
	MethodHostStreamClose = "host.stream.close"
	MethodHostAuthList    = "host.auth.list"
	MethodHostAuthSave    = "host.auth.save"
)

type Envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

type Error struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Retryable         bool   `json:"retryable,omitempty"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *Error) StatusCode() int {
	if e == nil {
		return 0
	}
	return e.HTTPStatus
}

func NewError(code, message string, httpStatus ...int) *Error {
	status := 0
	if len(httpStatus) > 0 {
		status = httpStatus[0]
	}
	return &Error{Code: code, Message: message, HTTPStatus: status}
}

func NewErrorEnvelope(code, message string, httpStatus ...int) ([]byte, error) {
	return json.Marshal(Envelope{OK: false, Error: NewError(code, message, httpStatus...)})
}

// ErrorEnvelopeFor preserves all error fields (including retryable metadata)
// when marshalling a lifecycle or method error back to the host.
func ErrorEnvelopeFor(err error) ([]byte, error) {
	if err == nil {
		return json.Marshal(Envelope{OK: false, Error: NewError("plugin_error", "unknown plugin error")})
	}
	var pluginErr *Error
	if errors.As(err, &pluginErr) && pluginErr != nil {
		return json.Marshal(Envelope{OK: false, Error: pluginErr})
	}
	return json.Marshal(Envelope{OK: false, Error: NewError("plugin_error", err.Error())})
}
