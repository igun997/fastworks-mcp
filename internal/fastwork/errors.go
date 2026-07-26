package fastwork

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrNoSession reports a client used before a session was established.
var ErrNoSession = errors.New("no active session: run `fastworks login`")

// ErrUnauthorized reports an expired or rejected access token.
var ErrUnauthorized = errors.New("unauthorized")

// APIError is the Fastwork error envelope.
type APIError struct {
	StatusCode int    `json:"-"`
	Method     string `json:"-"`
	URL        string `json:"-"`
	Code       string `json:"error_code"`
	Status     int    `json:"status"`
	Message    string `json:"message"`
	Body       string `json:"-"`
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("%s %s: http %d", e.Method, e.URL, e.StatusCode)}
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	if e.Code == "" && e.Message == "" && e.Body != "" {
		parts = append(parts, truncate(e.Body, 300))
	}
	return strings.Join(parts, ": ")
}

// Unwrap maps 401 responses to ErrUnauthorized so callers can retry auth.
func (e *APIError) Unwrap() error {
	if e.StatusCode == 401 {
		return ErrUnauthorized
	}
	return nil
}

func parseAPIError(method, url string, status int, body []byte) *APIError {
	apiErr := &APIError{StatusCode: status, Method: method, URL: url, Body: string(body)}
	var envelope struct {
		Error   *APIError `json:"error"`
		Message string    `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		if envelope.Error != nil {
			apiErr.Code = envelope.Error.Code
			apiErr.Status = envelope.Error.Status
			apiErr.Message = envelope.Error.Message
		} else if envelope.Message != "" {
			apiErr.Message = envelope.Message
		}
	}
	return apiErr
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
