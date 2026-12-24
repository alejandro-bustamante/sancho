// Package apierr defines the stable error codes returned by the API.
package apierr

import (
	"errors"
	"net/http"
)

// Code is a stable, machine-readable error identifier.
type Code string

const (
	NoSubscription    Code = "no_subscription"
	LoginFailed       Code = "login_failed"
	BadAppCredentials Code = "bad_app_credentials"
	NotAvailable      Code = "not_available"
	QualityNotAllowed Code = "quality_not_allowed"
	Timeout           Code = "timeout"
	InvalidRequest    Code = "invalid_request"
	Unauthorized      Code = "unauthorized"
	NotConfigured     Code = "not_configured"
	Unavailable       Code = "unavailable"
	Internal          Code = "internal"
	NotFound          Code = "not_found"
	APIKeyRequired    Code = "api_key_required"
	UserNotFound      Code = "user_not_found"
	Conflict          Code = "conflict"
	ISRCNotFound      Code = "isrc_not_found"
	Interrupted       Code = "interrupted"

	// Upgrade jobs: the current file is always left as it was.
	NotBetter           Code = "not_better"
	ISRCMismatch        Code = "isrc_mismatch"
	DurationMismatch    Code = "duration_mismatch"
	SourceTrackNotFound Code = "source_track_not_found"
	FileMissing         Code = "file_missing"
)

var statuses = map[Code]int{
	NoSubscription:    http.StatusPaymentRequired,
	LoginFailed:       http.StatusBadGateway,
	BadAppCredentials: http.StatusBadGateway,
	NotAvailable:      http.StatusNotFound,
	QualityNotAllowed: http.StatusUnprocessableEntity,
	Timeout:           http.StatusGatewayTimeout,
	InvalidRequest:    http.StatusBadRequest,
	Unauthorized:      http.StatusUnauthorized,
	NotConfigured:     http.StatusServiceUnavailable,
	Unavailable:       http.StatusServiceUnavailable,
	Internal:          http.StatusInternalServerError,
	NotFound:          http.StatusNotFound,
	APIKeyRequired:    http.StatusForbidden,
	UserNotFound:      http.StatusNotFound,
	Conflict:          http.StatusConflict,
	ISRCNotFound:      http.StatusUnprocessableEntity,
	Interrupted:       http.StatusInternalServerError,

	NotBetter:           http.StatusUnprocessableEntity,
	ISRCMismatch:        http.StatusUnprocessableEntity,
	DurationMismatch:    http.StatusUnprocessableEntity,
	SourceTrackNotFound: http.StatusNotFound,
	FileMissing:         http.StatusUnprocessableEntity,
}

// Error carries a stable code, a user-facing message and an HTTP status.
type Error struct {
	Code    Code
	Message string
	Status  int
}

// New builds an Error whose status is derived from the code.
func New(code Code, message string) *Error {
	status, ok := statuses[code]
	if !ok {
		status = http.StatusInternalServerError
	}
	return &Error{Code: code, Message: message, Status: status}
}

func (e *Error) Error() string { return e.Message }

// Body is the v1 response body: {"error":{"code","message"}}.
func (e *Error) Body() map[string]any {
	return map[string]any{"error": map[string]string{"code": string(e.Code), "message": e.Message}}
}

// As returns err as an *Error. Any other error becomes a generic internal
// error so raw error text never reaches the client.
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return New(Internal, "Error interno del servidor.")
}
